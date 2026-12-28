package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	"github.com/jamshedpur-tech/jsr-app/backend/services/gateway-ws/internal/hub"
	"github.com/nats-io/nats.go"
	"github.com/valkey-io/valkey-go"
)

func env(key, fallback string) string {
	if s := os.Getenv(key); s != "" {
		return s
	}
	return fallback
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	addr := ":" + env("PORT", "8081")
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		client := http.Client{Timeout: 2 * time.Second}
		resp, err := client.Get("http://127.0.0.1" + addr + "/readyz")
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("gateway: %s", resp.Status)
		}
		return nil
	}
	verifier, err := pkgauth.NewVerifierFromHex(os.Getenv("PASETO_PUBLIC_KEY"))
	if err != nil {
		return err
	}
	nc, err := nats.Connect(env("NATS_URL", nats.DefaultURL), nats.MaxReconnects(-1))
	if err != nil {
		return err
	}
	defer nc.Close()
	vk, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{env("VALKEY_ADDR", "127.0.0.1:6379")}})
	if err != nil {
		return err
	}
	defer vk.Close()
	h := hub.New(verifier, nc, env("CORE_API_URL", "http://core-api:8080"))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go h.RunPresence(ctx, vk)
	server := &http.Server{Addr: addr, ReadHeaderTimeout: 5 * time.Second, Handler: routes(h, func(ctx context.Context) bool {
		return nc.IsConnected() && vk.Do(ctx, vk.B().Ping().Build()).Error() == nil
	})}
	return serve(ctx, server, h)
}

func routes(h *hub.Hub, ready func(context.Context) bool) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /ws", h)
	mux.HandleFunc("GET /metrics", h.Metrics)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if !h.Ready() || !ready(ctx) {
			http.Error(w, "unavailable", 503)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	return mux
}

func serve(ctx context.Context, server *http.Server, h *hub.Hub) error {
	result := make(chan error, 1)
	go func() { result <- server.ListenAndServe() }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
	}
	deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	drained := make(chan error, 1)
	go func() { drained <- h.Drain(deadline) }()
	return errors.Join(server.Shutdown(deadline), <-drained)
}
