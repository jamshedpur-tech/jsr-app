package main

import (
	"context"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/services/gateway-ws/internal/hub"
	"google.golang.org/protobuf/proto"
)

func TestRoutes(t *testing.T) {
	h := hub.New(nil, nil, "")
	ready := true
	mux := routes(h, func(context.Context) bool { return ready })
	check := func(path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != status {
			t.Fatalf("%s status %d", path, w.Code)
		}
		return w.Body.String()
	}
	check("/readyz", 200)
	check("/ws?token=", 400)
	metrics := check("/metrics", 200)
	for _, name := range []string{"active_connections", "active_nats_subscriptions", "dropped_slow_consumers_total"} {
		if !strings.Contains(metrics, "gateway_"+name+" 0\n") {
			t.Error(metrics)
		}
	}
	ready = false
	check("/readyz", 503)
	check("/healthz", 200)
	ready = true
	if err := h.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("/readyz", 503)
	check("/ws", 503)
}

func TestHealthcheck(t *testing.T) {
	clientStatus := 200
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Error(r.URL.Path)
		}
		w.WriteHeader(clientStatus)
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	t.Setenv("PORT", port)
	args := os.Args
	defer func() { os.Args = args }()
	os.Args = []string{"/app", "healthcheck"}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	clientStatus = 503
	if err := run(); err == nil {
		t.Fatal("unhealthy returned success")
	}
}

func TestServeShutdown(t *testing.T) {
	h := hub.New(nil, nil, "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := serve(ctx, &http.Server{Addr: "127.0.0.1:0"}, h); err != nil || h.Ready() {
		t.Fatal("shutdown", err)
	}
}

func TestLiveSIGTERM(t *testing.T) {
	if os.Getenv("JSR_GATEWAY_TEST_CHILD") == "1" {
		if err := run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	url, addr := os.Getenv("JSR_TEST_NATS_URL"), os.Getenv("JSR_TEST_VALKEY_ADDR")
	if url == "" || addr == "" {
		t.Skip("requires dedicated NATS and Valkey test instances")
	}
	pub, priv, err := pkgauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := pkgauth.NewSigner(priv)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := signer.SignAccessToken(pkgauth.Claims{UserID: 9, Handle: "steel", DeviceID: "android"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := ln.Addr().String()
	_, port, _ := net.SplitHostPort(host)
	ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLiveSIGTERM$")
	cmd.Env = append(os.Environ(), "JSR_GATEWAY_TEST_CHILD=1", "PASETO_PUBLIC_KEY="+hex.EncodeToString(pub), "NATS_URL="+url, "VALKEY_ADDR="+addr, "PORT="+port)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	var ws *websocket.Conn
	for {
		ws, _, err = websocket.Dial(ctx, "ws://"+host+"/ws", nil)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	defer ws.CloseNow()
	data, err := proto.Marshal(&pb.ClientFrame{Payload: &pb.ClientFrame_Auth{Auth: &pb.AuthRequest{AccessToken: token}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = ws.Write(ctx, websocket.MessageBinary, data); err != nil {
		t.Fatal(err)
	}
	next := func() *pb.ServerFrame {
		_, data, err := ws.Read(ctx)
		f := new(pb.ServerFrame)
		if err != nil || proto.Unmarshal(data, f) != nil {
			t.Fatal("read", err)
		}
		return f
	}
	if next().GetAuthOk().GetUserId() != 9 {
		t.Fatal("auth failed")
	}
	start := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if f := next().GetForceResync(); f.GetReason() != "server_shutdown" || f.RetryAfterMs > 3000 {
		t.Fatal(f)
	}
	if _, _, err = ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err != nil || time.Since(start) > 5*time.Second {
		t.Fatal("drain", err)
	}
}
