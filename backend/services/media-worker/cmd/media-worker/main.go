package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/reaper"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/s3signer"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/store"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/verify"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

type api struct {
	auth    *pkgauth.Verifier
	objects *s3signer.Client
	insert  func(context.Context, string, int64, string, int64) error
}

func (a api) presign(w http.ResponseWriter, r *http.Request) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	claims, err := a.auth.VerifyAccessToken(token)
	if !strings.EqualFold(scheme, "Bearer") || err != nil {
		httpx.WriteError(w, 401, "unauthorized", "valid bearer token required")
		return
	}
	var req pb.PresignMediaRequest
	if err := httpx.ReadProto(r, &req, 4096); err != nil {
		status, code := httpx.ReadErrorStatus(err)
		httpx.WriteError(w, status, code, "invalid presign request")
		return
	}
	limit := map[string]int64{"chat": 2 << 20, "avatar": 256 << 10}[req.Purpose]
	if req.ContentLength <= 0 || req.ContentLength > limit || (req.ContentType != "image/webp" && req.ContentType != "image/avif") {
		httpx.WriteError(w, 400, httpx.CodeBadRequest, "invalid purpose, image type or length")
		return
	}
	key := fmt.Sprintf("%s/%d/%s.%s", req.Purpose, claims.UserID, rand.Text(), strings.TrimPrefix(req.ContentType, "image/"))
	upload, public, expires := a.objects.PresignPut(key, req.ContentType, req.ContentLength, time.Now())
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := a.insert(ctx, key, claims.UserID, req.ContentType, req.ContentLength); err != nil {
		httpx.WriteError(w, 503, httpx.CodeUnavailable, "could not reserve upload")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteProto(w, r, 200, &pb.PresignMediaResponse{UploadUrl: upload, ObjectKey: key, PublicUrl: public, ExpiresAtMs: expires.UnixMilli()})
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8082"
	}
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		res, err := (&http.Client{Timeout: 2500 * time.Millisecond}).Get("http://127.0.0.1:" + port + "/readyz")
		if err != nil || res.StatusCode != 200 {
			os.Exit(1)
		}
		res.Body.Close()
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, port); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, port string) error {
	interval := reaper.DefaultInterval
	if v := os.Getenv("REAPER_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return errors.New("invalid REAPER_INTERVAL")
		}
		interval = d
	}
	auth, err := pkgauth.NewVerifierFromHex(os.Getenv("PASETO_PUBLIC_KEY"))
	if err != nil {
		return err
	}
	objects, err := s3signer.FromEnv()
	if err != nil {
		return err
	}
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer db.Close()
	rows := store.Store{DB: db}
	nc, err := nats.Connect(os.Getenv("NATS_URL"), nats.MaxReconnects(-1))
	if err != nil {
		return err
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}
	if err = natsub.EnsureStreams(ctx, js); err != nil {
		return err
	}
	consumer, err := (verify.Worker{Rows: rows, Objects: objects}).Start(ctx, js)
	if err != nil {
		return err
	}
	defer consumer.Stop()
	go (reaper.Reaper{Rows: rows, Delete: objects.DeleteObject}).Run(ctx, interval)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/media/presign", api{auth, objects, rows.Insert}.presign)
	handler := httpx.Health(httpx.Check{Name: "postgres", Fn: db.Ping}, httpx.Check{Name: "nats", Fn: func(ctx context.Context) error {
		if !nc.IsConnected() {
			return errors.New("disconnected")
		}
		return nc.FlushWithContext(ctx)
	}})(mux)
	srv := &http.Server{Addr: ":" + port, Handler: handler, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}
