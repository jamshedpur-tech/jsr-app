package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil {
		t.Fatal(err)
	}
	want := config{Port: "8083", DatabaseURL: "postgres://x", NATSURL: "nats://127.0.0.1:4222",
		ValkeyAddr: "127.0.0.1:6379", Window: 2 * time.Second}
	if cfg != want {
		t.Fatalf("cfg = %+v\nwant  %+v", cfg, want)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"DATABASE_URL": "postgres://x", "PORT": "9000", "NATS_URL": "nats://nats:4222",
		"VALKEY_ADDR": "valkey:6379", "NOTIFY_COALESCE_WINDOW": "250ms",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != "9000" || cfg.NATSURL != "nats://nats:4222" || cfg.ValkeyAddr != "valkey:6379" ||
		cfg.Window != 250*time.Millisecond {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestLoadConfigRejectsInvalid(t *testing.T) {
	for name, m := range map[string]map[string]string{
		"no database":   {},
		"bad port":      {"DATABASE_URL": "x", "PORT": "http"},
		"port range":    {"DATABASE_URL": "x", "PORT": "70000"},
		"bad window":    {"DATABASE_URL": "x", "NOTIFY_COALESCE_WINDOW": "soon"},
		"zero window":   {"DATABASE_URL": "x", "NOTIFY_COALESCE_WINDOW": "0s"},
		"window > max":  {"DATABASE_URL": "x", "NOTIFY_COALESCE_WINDOW": "31s"},
		"negative wind": {"DATABASE_URL": "x", "NOTIFY_COALESCE_WINDOW": "-1s"},
	} {
		if _, err := loadConfig(env(m)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestRunFailsOnBadConfig(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := run(context.Background(), env(nil), log); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("err = %v", err)
	}
	if err := run(context.Background(), env(map[string]string{"DATABASE_URL": "::not a dsn"}), log); err == nil {
		t.Fatal("want DSN parse error")
	}
}

func TestHealthEndpoints(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var ready atomic.Bool
	h := newHandler(log, httpx.Check{Name: "consumer", Fn: func(context.Context) error {
		if !ready.Load() {
			return errors.New("no")
		}
		return nil
	}})
	srv := httptest.NewServer(h)
	defer srv.Close()

	get := func(path string) (int, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := get("/healthz"); code != 200 {
		t.Fatalf("/healthz = %d", code)
	}
	if code, body := get("/readyz"); code != 503 || !strings.Contains(body, `"consumer"`) {
		t.Fatalf("/readyz not ready = %d %s", code, body)
	}
	ready.Store(true)
	if code, _ := get("/readyz"); code != 200 {
		t.Fatalf("/readyz ready = %d", code)
	}
	if code, _ := get("/other"); code != 404 {
		t.Fatalf("/other = %d", code)
	}
}

func TestHealthcheckSubcommand(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var status atomic.Int32
	status.Store(http.StatusOK)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(int(status.Load()))
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	client := &http.Client{Timeout: time.Second}

	if code := healthcheck(env(map[string]string{"PORT": port}), client); code != 0 {
		t.Fatalf("healthy exit = %d", code)
	}
	status.Store(http.StatusServiceUnavailable)
	if code := healthcheck(env(map[string]string{"PORT": port}), client); code != 1 {
		t.Fatalf("unhealthy exit = %d", code)
	}
	srv.Close()
	if code := healthcheck(env(map[string]string{"PORT": port}), client); code != 1 {
		t.Fatalf("down exit = %d", code)
	}
}
