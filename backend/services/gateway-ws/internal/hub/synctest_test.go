package hub

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

func fixture(t *testing.T) (*Hub, string) {
	t.Helper()
	pub, priv, err := pkgauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := pkgauth.NewSigner(priv)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := pkgauth.NewVerifier(pub)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := signer.SignAccessToken(pkgauth.Claims{UserID: 7, DeviceID: "mobile", Handle: "steel"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := New(verifier, nil, "")
	h.subscribe = func(string, nats.MsgHandler) (func() error, error) { return func() error { return nil }, nil }
	return h, token
}

func marshal(t *testing.T, msg proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func authFrame(t *testing.T, token string) []byte {
	return marshal(t, &pb.ClientFrame{Payload: &pb.ClientFrame_Auth{Auth: &pb.AuthRequest{AccessToken: token, DeviceId: "mobile"}}})
}

type fakeSocket struct {
	in     chan []byte
	out    []*pb.ServerFrame
	code   websocket.StatusCode
	closed atomic.Bool
	pings  atomic.Int32
	pong   atomic.Bool
}

func (s *fakeSocket) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	select {
	case data := <-s.in:
		return websocket.MessageBinary, data, nil
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}
}
func (s *fakeSocket) Write(_ context.Context, _ websocket.MessageType, b []byte) error {
	f := new(pb.ServerFrame)
	if err := proto.Unmarshal(b, f); err != nil {
		return err
	}
	s.out = append(s.out, f)
	return nil
}
func (s *fakeSocket) Close(code websocket.StatusCode, _ string) error { s.code = code; return nil }
func (s *fakeSocket) CloseNow() error                                 { s.closed.Store(true); return nil }
func (s *fakeSocket) Ping(ctx context.Context) error {
	s.pings.Add(1)
	if s.pong.Load() {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func login(t *testing.T, h *Hub, token string) *fakeSocket {
	s := &fakeSocket{in: make(chan []byte, 1)}
	s.in <- authFrame(t, token)
	go h.newConn(s).run(t.Context())
	synctest.Wait()
	if len(s.out) != 1 || s.out[0].GetAuthOk().GetUserId() != 7 {
		t.Fatalf("auth: %v", s.out)
	}
	return s
}

func advance(d time.Duration) { time.Sleep(d); synctest.Wait() }

func TestAuthDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := fixture(t)
		s := new(fakeSocket)
		go h.newConn(s).run(t.Context())
		advance(5*time.Second - time.Nanosecond)
		if s.closed.Load() {
			t.Fatal("closed early")
		}
		advance(time.Nanosecond)
		if !s.closed.Load() || len(h.clients) != 0 || len(s.out) != 0 {
			t.Fatal("unauthenticated socket survived deadline")
		}
	})
}

func TestHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, token := fixture(t)
		silent := login(t, h, token)
		live := login(t, h, token)
		live.pong.Store(true)
		advance(29 * time.Second)
		if silent.pings.Load() != 0 {
			t.Fatal("early ping")
		}
		advance(time.Second)
		if silent.pings.Load() != 1 || live.pings.Load() != 1 {
			t.Fatal("missing ping")
		}
		advance(15*time.Second - time.Nanosecond)
		if silent.closed.Load() {
			t.Fatal("early timeout")
		}
		advance(time.Nanosecond)
		if !silent.closed.Load() || live.closed.Load() {
			t.Fatal("incorrect liveness")
		}
		advance(15 * time.Second)
		if live.pings.Load() != 2 {
			t.Fatal("missing second ping")
		}
		if err := h.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSharedSubscription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := fixture(t)
		var created, removed int
		var deliver nats.MsgHandler
		subject := natsub.ChannelMsg(10)
		h.subscribe = func(name string, fn nats.MsgHandler) (func() error, error) {
			if name != subject {
				t.Errorf("subject %s", name)
			}
			created++
			deliver = fn
			return func() error { removed++; return nil }, nil
		}
		var wg sync.WaitGroup
		clients := make([]*conn, 500)
		for i := range clients {
			c := h.newConn(nil)
			clients[i] = c
			wg.Go(func() {
				if err := h.join(c, subject); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if created != 1 || len(h.topics) != 1 {
			t.Fatalf("created %d", created)
		}
		deliver(&nats.Msg{Data: []byte("frame")})
		for i, c := range clients {
			if len(c.send) != 1 || string(<-c.send) != "frame" {
				t.Fatalf("missing fanout %d", i)
			}
			if i != 0 {
				wg.Go(func() { h.leave(c, subject) })
			}
		}
		wg.Wait()
		if removed != 0 {
			t.Fatal("early unsubscribe")
		}
		h.leave(clients[0], subject)
		if removed != 1 || len(h.topics) != 0 {
			t.Fatal("leaked NATS subscription")
		}
	})
}

func TestOverflow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, token := fixture(t)
		s := &fakeSocket{in: make(chan []byte, 1)}
		s.in <- authFrame(t, token)
		c := h.newConn(s)
		for range 64 {
			c.enqueue(nil)
		}
		if h.dropped.Load() != 0 {
			t.Fatal("early overflow")
		}
		for range 100 {
			c.enqueue(nil)
		}
		c.run(t.Context())
		if len(s.out) != 2 || s.code != 4008 || h.dropped.Load() != 1 {
			t.Fatalf("code %d, frames %v", s.code, s.out)
		}
		f := s.out[1].GetForceResync()
		if f.GetReason() != "slow_consumer" || f.RetryAfterMs != 1000 {
			t.Fatal(f)
		}
	})
}

func TestPresencePipeline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := fixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		batches := make(chan []int64, 3)
		go h.presence(ctx, func(_ context.Context, ids []int64) error {
			slices.Sort(ids)
			batches <- ids
			return nil
		})
		var clients []*conn
		for _, id := range []int64{7, 7, 8} {
			c := h.newConn(nil)
			c.claims.UserID = id
			h.register(c, cancel)
			h.activate(c)
			clients = append(clients, c)
		}
		advance(5*time.Second - time.Nanosecond)
		if len(batches) != 0 {
			t.Fatal("early flush")
		}
		advance(time.Nanosecond)
		h.remove(clients[0])
		h.remove(clients[2])
		advance(5 * time.Second)
		h.remove(clients[1])
		advance(5 * time.Second)
		if len(batches) != 2 || !slices.Equal(<-batches, []int64{7, 8}) || !slices.Equal(<-batches, []int64{7}) {
			t.Fatal(batches)
		}
	})
}

func TestSIGTERMDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, token := fixture(t)
		var sockets []*fakeSocket
		for range 24 {
			sockets = append(sockets, login(t, h, token))
		}
		pending := new(fakeSocket)
		go h.newConn(pending).run(t.Context())
		synctest.Wait()
		if len(h.topics) != 1 {
			t.Fatal("direct subscription not shared")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := h.Drain(ctx); err != nil {
			t.Fatal(err)
		}
		if h.Ready() || !pending.closed.Load() || len(h.topics)+len(h.clients)+len(h.users) != 0 {
			t.Fatal("incomplete drain")
		}
		for _, s := range sockets {
			if !s.closed.Load() || s.code != websocket.StatusGoingAway || len(s.out) != 2 {
				t.Fatal("missing drain")
			}
			f := s.out[1].GetForceResync()
			if f.GetReason() != "server_shutdown" || f.RetryAfterMs > 3000 {
				t.Fatal(f)
			}
		}
	})
}

func TestTypingThrottleAcrossDevices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := fixture(t)
		count := 0
		h.publish = func(_ string, _ []byte) error { count++; return nil }
		a, b := h.newConn(nil), h.newConn(nil)
		a.claims.UserID, b.claims.UserID = 7, 7
		h.pulse(a, 1)
		h.pulse(b, 2)
		advance(3*time.Second - time.Nanosecond)
		h.pulse(b, 1)
		if count != 2 {
			t.Fatal(count)
		}
		advance(time.Nanosecond)
		h.pulse(b, 1)
		if count != 3 {
			t.Fatal(count)
		}
	})
}

func TestBrokerRetryFanout(t *testing.T) {
	h, _ := fixture(t)
	handlers := make(map[string]nats.MsgHandler)
	h.subscribe = func(name string, fn nats.MsgHandler) (func() error, error) {
		handlers[name] = fn
		return func() error { return nil }, nil
	}
	a, b := h.newConn(nil), h.newConn(nil)
	first, second := natsub.ChannelMsg(1), natsub.ChannelMsg(2)
	for _, c := range []*conn{a, b} {
		for _, subject := range []string{first, second} {
			if err := h.join(c, subject); err != nil {
				t.Fatal(err)
			}
		}
	}
	created := func(id int64) *nats.Msg {
		return &nats.Msg{Data: encode(&pb.ServerFrame{Payload: &pb.ServerFrame_MessageCreated{MessageCreated: &pb.MessageCreated{Message: &pb.Message{Id: id}}}})}
	}
	typing := &nats.Msg{Data: encode(&pb.ServerFrame{Payload: &pb.ServerFrame_Typing{Typing: &pb.TypingBroadcast{ChannelId: 1}}})}
	for _, m := range []*nats.Msg{created(1), created(2), created(1), typing, typing} {
		handlers[first](m)
	}
	handlers[second](created(1))
	for _, c := range []*conn{a, b} {
		if len(c.send) != 5 {
			t.Fatalf("received %d frames, want 5", len(c.send))
		}
		for _, want := range []*nats.Msg{created(1), created(2), typing, typing, created(1)} {
			if !slices.Equal(<-c.send, want.Data) {
				t.Fatal("unexpected fanout order")
			}
		}
	}
	var r recentMessages
	for id := int64(1); id <= 257; id++ {
		if r.duplicate(created(id).Data) {
			t.Fatalf("dropped new ID %d", id)
		}
	}
	if !r.duplicate(created(2).Data) || r.duplicate(created(1).Data) {
		t.Fatal("wrong eviction boundary")
	}
}
