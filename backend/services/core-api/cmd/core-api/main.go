package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jamshedpur-tech/jsr-app/backend/migrations"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/auth"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/communities"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/config"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/mappins"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/messages"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/outbox"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/reports"
	syncsvc "github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/sync"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/users"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/valkey-io/valkey-go"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("core-api stopped", "error", err)
		os.Exit(1)
	}
}

func userIDFromCtx(ctx context.Context) (int64, bool) {
	claims, ok := auth.ClaimsFromContext(ctx)
	return claims.UserID, ok
}

func run() error {
	c, err := config.Load()
	if err != nil {
		return err
	}
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		client := http.Client{Timeout: 2500 * time.Millisecond}
		resp, err := client.Get("http://127.0.0.1:" + c.Port + "/readyz")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return errors.New("not ready")
		}
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	signer, err := pkgauth.NewSignerFromHex(c.PrivateKeyHex)
	if err != nil {
		return err
	}
	verifier, err := pkgauth.NewVerifier(signer.PublicKey())
	if err != nil {
		return err
	}
	ids, err := snowflake.New(c.NodeID)
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, c.DatabaseURL)
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer pool.Close()
	db := stdlib.OpenDBFromPool(pool)
	err = migrations.Up(ctx, db)
	db.Close()
	if err != nil {
		return err
	}
	nc, err := nats.Connect(c.NATSURL)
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
	vk, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{c.ValkeyAddr}})
	if err != nil {
		return err
	}
	defer vk.Close()
	ping := func(ctx context.Context) error { return vk.Do(ctx, vk.B().Ping().Build()).Error() }
	if err = ping(ctx); err != nil {
		return err
	}
	rate, err := httpx.NewValkeyRateLimiter(vk, "rl:core:", httpx.Limit{Burst: 120, Interval: 50 * time.Millisecond})
	if err != nil {
		return err
	}
	logger := slog.Default()
	otp, err := auth.NewOTPBucket(vk, logger, "rl:otp:", httpx.Limit{Burst: 1, Interval: time.Minute})
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	a := auth.Handler{DB: pool, IDs: ids, Signer: signer, Config: c,
		Google:  &auth.Google{ClientID: c.GoogleClientID},
		OTPRate: otp, DailyRate: auth.NewDailyOTPQuota(vk, logger),
	}
	a.Register(mux)
	require := auth.RequireAuth(verifier)

	communities.NewService(communities.NewPGStore(pool), ids, communities.NewValkeyPresence(vk), logger).
		RegisterRoutes(mux, require, userIDFromCtx)
	syncsvc.NewService(syncsvc.NewPGStore(pool), logger).RegisterRoutes(mux, require, userIDFromCtx)

	relay := outbox.New(outbox.NewPGStore(pool), js, outbox.Options{Logger: logger})
	msg, err := messages.New(messages.Config{
		Store: mentionStore{Store: messages.NewPGStore(pool), pool: pool},
		IDs:   ids,
		Slowmode: &messages.FallbackSlowmode{
			Primary:  messages.NewValkeySlowmode(vk),
			Fallback: messages.NewMemorySlowmode(time.Now),
			Logger:   logger,
		},
		OutboxWake: relay.WakeCh(),
		Logger:     logger,
	})
	if err != nil {
		return err
	}
	msg.RegisterRoutes(mux, require, userIDFromCtx)

	// Map pins: per-user Valkey buckets, applied inside the handlers after
	// authentication. Burst 2 / 10m allows at most 2 pins in any 10 minutes.
	pinRate, err := httpx.NewValkeyRateLimiter(vk, "rl:map-pin:", httpx.Limit{Burst: 2, Interval: 10 * time.Minute})
	if err != nil {
		return err
	}
	voteRate, err := httpx.NewValkeyRateLimiter(vk, "rl:map-vote:", httpx.Limit{Burst: 30, Interval: 2 * time.Second})
	if err != nil {
		return err
	}
	pinStore := mappins.NewPGStore(pool)
	pins, err := mappins.New(mappins.Config{
		Store:      pinStore,
		IDs:        ids,
		CreateRate: pinRate,
		VoteRate:   voteRate,
		OutboxWake: relay.WakeCh(),
		Logger:     logger,
	})
	if err != nil {
		return err
	}
	pins.RegisterRoutes(mux, require, userIDFromCtx)
	sweeper := mappins.NewSweeper(pinStore, ids, relay.WakeCh(), logger)

	u := users.Handler{DB: pool}
	mux.Handle("PATCH /v1/me", require(http.HandlerFunc(u.Update)))
	mux.Handle("PATCH /v1/users/me", require(http.HandlerFunc(u.Update)))
	mux.Handle("POST /v1/devices/push-token", require(http.HandlerFunc(u.PushToken)))
	mux.Handle("POST /v1/reports", require(reports.Handler{DB: pool, IDs: ids}))
	otpIP, err := auth.NewOTPBucket(vk, logger, "rl:otp-ip:", httpx.Limit{Burst: 5, Interval: 30 * time.Second})
	if err != nil {
		return err
	}
	key := httpx.RateLimitOptions{FailOpen: true, Logger: logger, Key: func(r *http.Request) string { return clientIP(r, c.AppEnv) }}
	otpOnly := httpx.RateLimitOptions{Logger: logger, Key: func(r *http.Request) string {
		if _, pattern := mux.Handler(r); pattern == "POST /v1/auth/otp/request" {
			return key.Key(r)
		}
		return ""
	}}
	handler := httpx.Chain(mux, httpx.RequestID, httpx.Health(
		httpx.Check{Name: "postgres", Fn: pool.Ping},
		httpx.Check{Name: "nats", Fn: nc.FlushWithContext},
		httpx.Check{Name: "valkey", Fn: ping}),
		httpx.Logger(nil), httpx.Recover(nil), httpx.CORS(nil),
		httpx.RateLimit(rate, key), httpx.RateLimit(otpIP, otpOnly))
	srv := http.Server{Addr: ":" + c.Port, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	// Join the relay and the map sweeper before closing NATS and Postgres,
	// including on listen failure.
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		relay.Run(ctx)
	}()
	defer func() {
		stop()
		<-relayDone
	}()
	// Deferred after the relay so it runs first (LIFO): the sweeper is joined,
	// then the relay, then NATS and the Postgres pool close.
	sweepDone := make(chan struct{})
	go func() {
		defer close(sweepDone)
		sweeper.Run(ctx)
	}()
	defer func() {
		stop()
		<-sweepDone
	}()

	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(drain); err != nil {
			srv.Close()
			return err
		}
		return nil
	}
}

// Production Compose exposes core-api only through Caddy, which appends
// the peer address to X-Forwarded-For. Never trust a client-supplied prefix.
func clientIP(r *http.Request, env string) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if env == "prod" && net.ParseIP(host).IsPrivate() {
		values := r.Header.Values("X-Forwarded-For")
		if len(values) > 0 {
			last := values[len(values)-1]
			if ip := net.ParseIP(strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:])); ip != nil {
				return ip.String()
			}
		}
	}
	return host
}
