// Command notify-worker consumes push requests from JetStream, suppresses
// online and muted recipients, coalesces bursts per (user, channel) and
// sends data-only FCM HTTP v1 pushes.
//
// Environment:
//
//	PORT                    health server port (default 8083)
//	DATABASE_URL            PostgreSQL DSN (required)
//	NATS_URL                default nats://127.0.0.1:4222
//	VALKEY_ADDR             default 127.0.0.1:6379
//	NOTIFY_COALESCE_WINDOW  Go duration, default 2s, max 10s
//	FCM_CREDENTIALS_JSON    service-account JSON (or path); unset = dev log sender
//	FCM_PROJECT_ID          Firebase project ID (defaults to the key's project_id)
//
// "notify-worker healthcheck" probes /healthz on PORT and exits 0 or 1, for
// Docker HEALTHCHECK in shell-less distroless images.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/valkey-io/valkey-go"

	"github.com/jamshedpur-tech/jsr-app/backend/services/notify-worker/internal/coalesce"
	"github.com/jamshedpur-tech/jsr-app/backend/services/notify-worker/internal/consumer"
	"github.com/jamshedpur-tech/jsr-app/backend/services/notify-worker/internal/fcm"
	"github.com/jamshedpur-tech/jsr-app/backend/services/notify-worker/internal/suppress"
)

const (
	defaultPort = "8083"
	// maxWindow keeps the coalescing window far below the 30s AckWait so
	// buffered messages are acked before JetStream redelivers them.
	maxWindow       = 10 * time.Second
	shutdownTimeout = 5 * time.Second
	pgMaxConns      = 4
)

type config struct {
	Port        string
	DatabaseURL string
	NATSURL     string
	ValkeyAddr  string
	Window      time.Duration
}

func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		Port:        getenv("PORT"),
		DatabaseURL: getenv("DATABASE_URL"),
		NATSURL:     getenv("NATS_URL"),
		ValkeyAddr:  getenv("VALKEY_ADDR"),
		Window:      coalesce.DefaultWindow,
	}
	if cfg.Port == "" {
		cfg.Port = defaultPort
	}
	if p, err := strconv.Atoi(cfg.Port); err != nil || p < 1 || p > 65535 {
		return config{}, fmt.Errorf("invalid PORT %q", cfg.Port)
	}
	if cfg.DatabaseURL == "" {
		return config{}, errors.New("DATABASE_URL is required")
	}
	if cfg.NATSURL == "" {
		cfg.NATSURL = nats.DefaultURL
	}
	if cfg.ValkeyAddr == "" {
		cfg.ValkeyAddr = "127.0.0.1:6379"
	}
	if w := getenv("NOTIFY_COALESCE_WINDOW"); w != "" {
		d, err := time.ParseDuration(w)
		if err != nil || d <= 0 || d > maxWindow {
			return config{}, fmt.Errorf("invalid NOTIFY_COALESCE_WINDOW %q (want 0 < d <= %v)", w, maxWindow)
		}
		cfg.Window = d
	}
	return cfg, nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(os.Getenv, &http.Client{Timeout: 2 * time.Second}))
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Getenv, log); err != nil {
		log.Error("notify-worker exited", "err", err)
		os.Exit(1)
	}
}

// healthcheck returns 0 when GET /healthz on PORT answers 200.
func healthcheck(getenv func(string) string, client *http.Client) int {
	port := getenv("PORT")
	if port == "" {
		port = defaultPort
	}
	resp, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", port) + "/healthz")
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func run(ctx context.Context, getenv func(string) string, log *slog.Logger) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}

	pgCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	pgCfg.MaxConns = pgMaxConns
	pool, err := pgxpool.NewWithConfig(ctx, pgCfg)
	if err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	defer pool.Close()

	vk, err := valkey.NewClient(valkey.ClientOption{
		InitAddress:  []string{cfg.ValkeyAddr},
		DisableCache: true, // plain MGET lookups; no client-side tracking
	})
	if err != nil {
		return fmt.Errorf("valkey: %w", err)
	}
	defer vk.Close()

	nc, err := nats.Connect(cfg.NATSURL, nats.Name("notify-worker"), nats.MaxReconnects(-1))
	if err != nil {
		return fmt.Errorf("nats: %w", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return fmt.Errorf("jetstream: %w", err)
	}

	sender, realFCM, err := fcm.NewFromEnv(getenv, log)
	if err != nil {
		return err
	}
	if realFCM {
		log.Info("FCM HTTP v1 sender enabled")
	} else {
		log.Info("FCM credentials not set; pushes are logged by the dev sender")
	}
	disp := &fcm.Dispatcher{Tokens: &fcm.PGTokenStore{DB: pool}, Sender: sender, Log: log}
	coal := coalesce.New(func(ctx context.Context, g coalesce.Group) error {
		res, err := disp.Deliver(ctx, g.UserID, g.Payload(), g.CollapseKey())
		log.DebugContext(ctx, "coalesced push delivered",
			"user_id", g.UserID, "channel_id", g.ChannelID, "count", g.Count,
			"sent", res.Sent, "stale", res.Stale, "failed", res.Failed)
		return err
	}, coalesce.Options{Window: cfg.Window})

	runner := &consumer.Runner{
		JS: js,
		Processor: &consumer.Processor{
			Filter: &suppress.Suppressor{
				Presence: &suppress.ValkeyPresence{Client: vk},
				Mutes:    &suppress.PGMutes{DB: pool},
				Log:      log,
			},
			Buffer: coal,
			Log:    log,
		},
		Log: log,
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           newHandler(log, readinessChecks(runner, nc, pool, vk)...),
		ReadHeaderTimeout: 5 * time.Second,
	}
	srvErr := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			srvErr <- err
		}
	}()

	// The coalescer has its own lifetime: it is drained only after the
	// consumer stops, so messages pulled during shutdown are still flushed.
	coalCtx, stopCoal := context.WithCancel(context.Background())
	coalDone := make(chan struct{})
	go func() { coal.Run(coalCtx); close(coalDone) }()

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	go func() {
		select {
		case err := <-srvErr:
			log.Error("health server failed", "err", err)
			cancelRun()
		case <-runCtx.Done():
		}
	}()
	log.Info("notify-worker started", "port", cfg.Port, "window", cfg.Window.String())
	runErr := runner.Run(runCtx)

	log.Info("shutting down: flushing buffered notifications", "pending", coal.Pending())
	stopCoal()
	<-coalDone
	// Acks are fire-and-forget publishes; make sure the server has them
	// before the deferred Close.
	if err := nc.FlushTimeout(shutdownTimeout); err != nil {
		log.Warn("nats flush", "err", err)
	}
	shCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	return runErr
}

func readinessChecks(r *consumer.Runner, nc *nats.Conn, pool *pgxpool.Pool, vk valkey.Client) []httpx.Check {
	return []httpx.Check{
		{Name: "consumer", Fn: func(context.Context) error {
			if !r.Ready() {
				return errors.New("not consuming")
			}
			return nil
		}},
		{Name: "nats", Fn: func(context.Context) error {
			if !nc.IsConnected() {
				return errors.New("disconnected")
			}
			return nil
		}},
		{Name: "postgres", Fn: pool.Ping},
		{Name: "valkey", Fn: func(ctx context.Context) error {
			return vk.Do(ctx, vk.B().Ping().Build()).Error()
		}},
	}
}

// newHandler serves /healthz and /readyz; every other path is 404.
func newHandler(log *slog.Logger, checks ...httpx.Check) http.Handler {
	return httpx.Chain(http.NotFoundHandler(), httpx.Recover(log), httpx.Health(checks...))
}
