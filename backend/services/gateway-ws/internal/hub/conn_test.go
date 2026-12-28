package hub

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go"
	"github.com/valkey-io/valkey-go"
	"google.golang.org/protobuf/proto"
)

func dial(t *testing.T, h http.Handler) (context.Context, *websocket.Conn) {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return ctx, ws
}

func receive(t *testing.T, ctx context.Context, ws *websocket.Conn) *pb.ServerFrame {
	t.Helper()
	kind, b, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f := new(pb.ServerFrame)
	if kind != websocket.MessageBinary || proto.Unmarshal(b, f) != nil {
		t.Fatal("invalid ServerFrame")
	}
	return f
}

func connect(t *testing.T, h *Hub, token string) (context.Context, *websocket.Conn) {
	t.Helper()
	ctx, ws := dial(t, h)
	if err := ws.Write(ctx, websocket.MessageBinary, authFrame(t, token)); err != nil {
		t.Fatal(err)
	}
	ok := receive(t, ctx, ws).GetAuthOk()
	if ok.GetUserId() != 7 || ok.HeartbeatIntervalMs != 30000 || ok.ServerTimeMs <= 0 {
		t.Fatal(ok)
	}
	return ctx, ws
}

func TestRejectCredentials(t *testing.T) {
	h, token := fixture(t)
	for _, q := range []string{"token=", "a=1&%74oken=test", "access_token=test"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/ws?"+q, nil))
		if rec.Code != 400 {
			t.Fatal(rec.Code)
		}
	}
	for _, tc := range []struct {
		kind websocket.MessageType
		data []byte
	}{
		{websocket.MessageText, authFrame(t, token)},
		{websocket.MessageBinary, authFrame(t, "invalid")},
		{websocket.MessageBinary, marshal(t, &pb.ClientFrame{Payload: &pb.ClientFrame_Ping{Ping: &pb.PingFrame{}}})},
	} {
		ctx, ws := dial(t, h)
		if err := ws.Write(ctx, tc.kind, tc.data); err != nil {
			t.Fatal(err)
		}
		_, _, err := ws.Read(ctx)
		if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Fatal(err)
		}
	}
}

func TestBinarySession(t *testing.T) {
	h, token := fixture(t)
	sent := &pb.SendMessageRequest{ChannelId: 42, ClientNonce: "nonce", Body: "hi"}
	read := &pb.AckReadRequest{ChannelId: 42, LastReadId: 99}
	seen := make(chan bool, 1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Accept") != "application/x-protobuf" {
			t.Error("missing bearer or protobuf accept")
		}
		data, _ := io.ReadAll(r.Body)
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/bootstrap":
			w.Write(marshal(t, &pb.BootstrapResponse{Channels: []*pb.Channel{{Id: 42}}}))
		case "POST /v1/messages":
			msg := new(pb.SendMessageRequest)
			if proto.Unmarshal(data, msg) != nil {
				t.Error("bad protobuf")
			}
			if msg.Body == "limited" {
				w.WriteHeader(429)
				return
			}
			if !proto.Equal(msg, sent) {
				t.Error(msg)
			}
			w.Write(marshal(t, &pb.Message{Id: 99, ChannelId: 42, CreatedAtMs: 1234}))
		case "POST /v1/channels/42/read":
			msg := new(pb.AckReadRequest)
			seen <- proto.Unmarshal(data, msg) == nil && proto.Equal(msg, read)
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer api.Close()
	h.core = api.URL
	handlers := map[string]nats.MsgHandler{}
	h.subscribe = func(s string, fn nats.MsgHandler) (func() error, error) {
		handlers[s] = fn
		return func() error { delete(handlers, s); return nil }, nil
	}
	h.publish = func(s string, data []byte) error {
		if s != natsub.ChannelMsg(42) {
			t.Errorf("subject %s", s)
		}
		handlers[s](&nats.Msg{Data: data})
		return nil
	}
	ctx, ws := connect(t, h, token)
	send := func(f *pb.ClientFrame) {
		t.Helper()
		if err := ws.Write(ctx, websocket.MessageBinary, marshal(t, f)); err != nil {
			t.Fatal(err)
		}
	}
	next := func() *pb.ServerFrame { return receive(t, ctx, ws) }
	send(&pb.ClientFrame{Payload: &pb.ClientFrame_Ping{Ping: &pb.PingFrame{ClientTimeMs: 123}}})
	if pong := next().GetPong(); pong.GetClientTimeMs() != 123 || pong.ServerTimeMs <= 0 {
		t.Fatal(pong)
	}
	subscribe := func(ids ...int64) {
		send(&pb.ClientFrame{Seq: 8, Payload: &pb.ClientFrame_Subscribe{Subscribe: &pb.SubscribeChannelsRequest{ChannelIds: ids}}})
	}
	subscribe(43)
	if err := next().GetError(); err.GetCode() != pb.ErrorCode_ERROR_CODE_FORBIDDEN || err.RefSeq != 8 {
		t.Fatal(err)
	}
	subscribe(42, 42)
	typing := &pb.ClientFrame{Payload: &pb.ClientFrame_Typing{Typing: &pb.TypingPulse{ChannelId: 42}}}
	send(typing)
	if f := next().GetTyping(); f.GetUserId() != 7 || f.ChannelId != 42 || f.DisplayName != "steel" {
		t.Fatal(f)
	}
	send(&pb.ClientFrame{Seq: 12, Payload: &pb.ClientFrame_SendMessage{SendMessage: sent}})
	if ack := next().GetMessageAck(); !proto.Equal(ack, &pb.MessageAck{RefSeq: 12, ChannelId: 42, ClientNonce: "nonce", MessageId: 99, CreatedAtMs: 1234}) {
		t.Fatal(ack)
	}
	send(&pb.ClientFrame{Payload: &pb.ClientFrame_AckRead{AckRead: read}})
	send(&pb.ClientFrame{Seq: 14, Payload: &pb.ClientFrame_SendMessage{SendMessage: &pb.SendMessageRequest{Body: "limited"}}})
	if err := next().GetError(); err.GetCode() != pb.ErrorCode_ERROR_CODE_RATE_LIMITED || err.RefSeq != 14 {
		t.Fatal(err)
	}
	if len(seen) != 1 || !<-seen {
		t.Fatal("missing read request")
	}
	subscribe()
	send(typing)
	if err := next().GetError(); err.GetCode() != pb.ErrorCode_ERROR_CODE_FORBIDDEN {
		t.Fatal(err)
	}
	drained := make(chan error, 1)
	go func() { drained <- h.Drain(ctx) }()
	if f := next().GetForceResync(); f.GetReason() != "server_shutdown" {
		t.Fatal(f)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatal(err)
	}
	if err := <-drained; err != nil {
		t.Fatal(err)
	}
	if len(handlers) != 0 {
		t.Fatal("handlers remain")
	}
}

func TestLiveAdapters(t *testing.T) {
	url, addr := os.Getenv("JSR_TEST_NATS_URL"), os.Getenv("JSR_TEST_VALKEY_ADDR")
	if url == "" || addr == "" {
		t.Skip("requires dedicated NATS and Valkey test instances")
	}
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	vk, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}})
	if err != nil {
		t.Fatal(err)
	}
	defer vk.Close()
	h := New(nil, nc, "")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	c := h.newConn(nil)
	id := time.Now().UnixNano()
	c.claims.UserID = id
	h.register(c, cancel)
	h.activate(c)
	defer h.remove(c)
	subj := natsub.UserDirect(id)
	if err := h.join(c, subj); err != nil {
		t.Fatal(err)
	}
	if err := nc.Publish(subj, []byte("direct")); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-c.send:
		if string(data) != "direct" {
			t.Fatal(data)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	h.leave(c, subj)
	if nc.NumSubscriptions() != 0 {
		t.Fatal("subscription leaked")
	}
	key := fmt.Sprintf("p:%d", id)
	done := make(chan struct{})
	go func() { defer close(done); h.RunPresence(ctx, vk) }()
	defer func() { cancel(); <-done }()
	for {
		value, err := vk.Do(ctx, vk.B().Get().Key(key).Build()).ToString()
		if err == nil && value == "1" {
			break
		}
		if !valkey.IsValkeyNil(err) {
			t.Fatalf("value %s, err %v", value, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	ttl, err := vk.Do(ctx, vk.B().Ttl().Key(key).Build()).ToInt64()
	if err != nil || ttl < 63 || ttl > 65 {
		t.Fatalf("ttl %d %v", ttl, err)
	}
}

// Hold the writer at the first application frame while fanout fills the queue.
// A real client verifies both the final protobuf and the WebSocket close code.
type stalledWriter struct {
	*websocket.Conn
	blocked chan struct{}
	release chan struct{}
	writes  int
}

func (s *stalledWriter) Write(ctx context.Context, kind websocket.MessageType, data []byte) error {
	s.writes++
	if s.writes == 2 {
		close(s.blocked)
		select {
		case <-s.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.Conn.Write(ctx, kind, data)
}

func TestOverflowOnWire(t *testing.T) {
	h, token := fixture(t)
	blocked, release := make(chan struct{}), make(chan struct{})
	handlers := make(chan nats.MsgHandler, 1)
	h.subscribe = func(_ string, fn nats.MsgHandler) (func() error, error) {
		handlers <- fn
		return func() error { return nil }, nil
	}
	ctx, ws := dial(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		h.newConn(&stalledWriter{Conn: peer, blocked: blocked, release: release}).run(r.Context())
	}))
	if err := ws.Write(ctx, websocket.MessageBinary, authFrame(t, token)); err != nil {
		t.Fatal(err)
	}
	if receive(t, ctx, ws).GetAuthOk() == nil {
		t.Fatal("auth")
	}
	deliver := <-handlers
	msg := &nats.Msg{Data: encode(&pb.ServerFrame{Payload: &pb.ServerFrame_Pong{Pong: &pb.PongFrame{}}})}
	deliver(msg)
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for range 65 {
		deliver(msg)
	}
	close(release)
	if receive(t, ctx, ws).GetPong() == nil {
		t.Fatal("missing in-flight frame")
	}
	f := receive(t, ctx, ws).GetForceResync()
	if f.GetReason() != "slow_consumer" || f.RetryAfterMs != 1000 {
		t.Fatal(f)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != 4008 {
		t.Fatal(err)
	}
}
