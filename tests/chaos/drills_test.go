package chaos

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
)

const channel = 202

var client = http.Client{Timeout: 4 * time.Second}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	data, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v %s", args, err, data)
	}
	return strings.TrimSpace(string(data))
}

func post(t *testing.T, token, path string, in, out proto.Message) {
	t.Helper()
	b, err := proto.Marshal(in)
	check(t, err)
	req, err := http.NewRequest("POST", "http://127.0.0.1:8080/v1/"+path, bytes.NewReader(b))
	check(t, err)
	req.Header.Set("Content-Type", httpx.ContentTypeProto)
	req.Header.Set("Accept", httpx.ContentTypeProto)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	check(t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	check(t, err)
	if res.StatusCode/100 != 2 {
		t.Fatalf("%s: %s %s", path, res.Status, data)
	}
	check(t, proto.Unmarshal(data, out))
}

func authenticate(t *testing.T, name string) *pb.AuthTokens {
	a := new(pb.AuthTokens)
	post(t, "", "auth/google", &pb.GoogleAuthRequest{IdToken: "dev:" + name + "@example.org:Chaos", DeviceId: name}, a)
	if a.GetUser().GetId() <= 0 || a.AccessToken == "" {
		t.Fatal("invalid login")
	}
	return a
}

func login(t *testing.T, name string) *pb.AuthTokens {
	a := authenticate(t, name)
	post(t, a.AccessToken, "communities/join", &pb.JoinCommunityRequest{Target: &pb.JoinCommunityRequest_CommunityId{CommunityId: 20}}, new(pb.Community))
	return a
}

func send(t *testing.T, a *pb.AuthTokens) int64 {
	nonce := uuid.NewString()
	m := new(pb.Message)
	post(t, a.AccessToken, "messages", &pb.SendMessageRequest{ChannelId: channel, ClientNonce: nonce, Body: "chaos " + nonce}, m)
	if m.Id <= 0 || m.ClientNonce != nonce || m.ChannelId != channel {
		t.Fatal("invalid message response")
	}
	return m.Id
}

func read(t *testing.T, c *websocket.Conn) *pb.ServerFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	kind, b, err := c.Read(ctx)
	check(t, err)
	if kind != websocket.MessageBinary {
		t.Fatal("nonbinary frame")
	}
	f := new(pb.ServerFrame)
	check(t, proto.Unmarshal(b, f))
	if f.GetError() != nil {
		t.Fatal(f.GetError())
	}
	return f
}

func connect(t *testing.T, a *pb.AuthTokens, slow bool) *websocket.Conn {
	opt := &websocket.DialOptions{}
	if slow {
		// Restrict the TCP receive window so a paused reader fills the server queue.
		opt.HTTPClient = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err == nil {
				err = c.(*net.TCPConn).SetReadBuffer(256 << 10)
			}
			return c, err
		}}}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws://127.0.0.1:8081/ws", opt)
	check(t, err)
	t.Cleanup(func() { c.CloseNow() })
	c.SetReadLimit(1 << 20)
	write := func(f *pb.ClientFrame) {
		b, err := proto.Marshal(f)
		check(t, err)
		check(t, c.Write(ctx, websocket.MessageBinary, b))
	}
	write(&pb.ClientFrame{Payload: &pb.ClientFrame_Auth{Auth: &pb.AuthRequest{AccessToken: a.AccessToken}}})
	if read(t, c).GetAuthOk().GetUserId() != a.User.Id {
		t.Fatal("auth mismatch")
	}
	write(&pb.ClientFrame{Payload: &pb.ClientFrame_Subscribe{Subscribe: &pb.SubscribeChannelsRequest{ChannelIds: []int64{channel}}}})
	// Subscribe has no ACK. A subsequent pong fences the gateway read loop.
	write(&pb.ClientFrame{Payload: &pb.ClientFrame_Ping{Ping: &pb.PingFrame{ClientTimeMs: 1}}})
	if read(t, c).GetPong().GetClientTimeMs() != 1 {
		t.Fatal("missing pong")
	}
	return c
}

func outbox(t *testing.T) string {
	return docker(t, "exec", os.Getenv("POSTGRES_ID"), "psql", "-U", "jsr", "-Atc",
		fmt.Sprintf("SELECT count(*),count(published_at) FROM event_outbox WHERE subject='%s'", natsub.ChannelMsg(channel)))
}

func broker(t *testing.T) {
	peer := connect(t, login(t, "observer"), false)
	a := login(t, "sender")
	nc, err := nats.Connect(nats.DefaultURL)
	check(t, err)
	defer nc.Close()
	js, err := jetstream.New(nc)
	check(t, err)
	s, err := js.Stream(t.Context(), natsub.StreamEvents)
	check(t, err)
	before := s.CachedInfo().State.LastSeq
	id := os.Getenv("NATS_ID")
	want := map[int64]bool{}
	func() {
		docker(t, "pause", id)
		defer docker(t, "unpause", id)
		start := time.Now()
		for range 50 {
			want[send(t, a)] = true
		}
		if rows := outbox(t); rows != "50|0" || len(want) != 50 {
			t.Fatalf("pending rows %s, distinct sends %d", rows, len(want))
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal("exceeded pause window")
		}
		time.Sleep(5*time.Second - time.Since(start))
	}()
	deadline := time.Now().Add(12 * time.Second)
	for outbox(t) != "50|50" {
		if time.Now().After(deadline) {
			t.Fatal("outbox did not drain")
		}
		time.Sleep(100 * time.Millisecond)
	}
	info, err := s.Info(t.Context())
	check(t, err)
	deliveredIDs := make(map[int64]bool)
	for i := before + 1; i <= info.State.LastSeq; i++ {
		msg, err := s.GetMsg(t.Context(), i)
		check(t, err)
		if msg.Subject != natsub.ChannelMsg(channel) {
			continue
		}
		f := new(pb.ServerFrame)
		check(t, proto.Unmarshal(msg.Data, f))
		mid := f.GetMessageCreated().GetMessage().GetId()
		if !want[mid] || !strings.HasPrefix(msg.Header.Get("Nats-Msg-Id"), "outbox-") {
			t.Fatalf("unexpected or duplicate event %d", mid)
		}
		deliveredIDs[mid] = true
		delete(want, mid)
	}
	if len(want) != 0 {
		t.Fatalf("missing IDs %v", want)
	}
	t.Log("NATS paused 5s, pending=50, published=50, JetStream=50/50, duplicates=0, lost=0")
	// Fence the live subscription after the relay has received all PubAcks.
	// A core NATS subscription and a durable stream can see different totals.
	marker, err := proto.Marshal(&pb.ServerFrame{Payload: &pb.ServerFrame_Typing{Typing: &pb.TypingBroadcast{ChannelId: channel, UserId: a.User.Id}}})
	check(t, err)
	check(t, nc.Publish(natsub.ChannelMsg(channel), marker))
	var duplicates []int64
	seen := make(map[int64]bool)
	for {
		f := read(t, peer)
		if f.GetTyping() != nil {
			break
		}
		mid := f.GetMessageCreated().GetMessage().GetId()
		if seen[mid] {
			duplicates = append(duplicates, mid)
		} else if !deliveredIDs[mid] {
			t.Fatalf("unexpected WS event %d", mid)
		}
		seen[mid] = true
		delete(deliveredIDs, mid)
	}
	t.Logf("live WS unique=%d/50, duplicates=%d, lost=%d, repeated IDs=%v", len(seen), len(duplicates), len(deliveredIDs), duplicates)
	if len(duplicates) != 0 || len(deliveredIDs) != 0 {
		t.Error("live delivery mismatch")
	}
}

func delivered(t *testing.T, c *websocket.Conn, want int64) {
	t.Helper()
	if got := read(t, c).GetMessageCreated().GetMessage().GetId(); got != want {
		t.Fatalf("WS got %d want %d", got, want)
	}
}

func valkey(t *testing.T) {
	a := login(t, "online")
	c := connect(t, a, false)
	id := os.Getenv("VALKEY_ID")
	key := fmt.Sprintf("p:%d", a.User.Id)
	presence := func(start time.Time) {
		for time.Since(start) < 10*time.Second {
			if docker(t, "exec", id, "valkey-cli", "GET", key) == "1" && time.Since(start) < 10*time.Second {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("presence timeout")
	}
	presence(time.Now())
	delivered(t, c, send(t, a))
	start := time.Now()
	cmd := exec.Command("docker", "restart", id)
	check(t, cmd.Start())
	done := make(chan struct{})
	var restartErr error
	go func() { restartErr = cmd.Wait(); close(done) }()
	// A failed login must not end the independent authenticated send probe.
	t.Run("traffic", func(t *testing.T) {
		probe := func(t *testing.T, request func()) {
			t.Parallel()
			count := 0
			defer func() { t.Logf("successful requests during restart=%d", count) }()
			for {
				select {
				case <-done:
					if count == 0 {
						t.Error("no completed probes")
					}
					return
				default:
				}
				request()
				count++
				time.Sleep(15 * time.Millisecond)
			}
		}
		t.Run("messages", func(t *testing.T) { probe(t, func() { delivered(t, c, send(t, a)) }) })
		t.Run("auth", func(t *testing.T) { probe(t, func() { authenticate(t, "active") }) })
	})
	<-done
	check(t, restartErr)
	presence(start)
	t.Logf("presence restored in %s", time.Since(start).Round(time.Millisecond))
	delivered(t, c, send(t, login(t, "active")))
	t.Log("post-restart auth and delivery on original WS passed")
}

func reconnect(t *testing.T) {
	a := login(t, "offline")
	sender := login(t, "sender")
	c := connect(t, a, false)
	cursor := send(t, sender)
	delivered(t, c, cursor)
	check(t, c.CloseNow())
	var ids []int64
	for range 30 {
		ids = append(ids, send(t, sender))
	}
	connect(t, a, false)
	result := new(pb.SyncResponse)
	post(t, a.AccessToken, "sync", &pb.SyncRequest{Cursors: []*pb.SyncChannelCursor{{ChannelId: channel, LastSeenId: cursor}}}, result)
	if len(result.Channels) != 1 || result.Channels[0].ChannelId != channel || result.Channels[0].HasMore || len(result.Channels[0].Messages) != 30 {
		t.Fatal("expected one complete 30-message page")
	}
	prev := cursor
	for i, m := range result.Channels[0].Messages {
		if m.Id != ids[i] || m.Id <= prev {
			t.Fatalf("index %d got %d want %d after %d", i, m.Id, ids[i], prev)
		}
		prev = m.Id
	}
	t.Logf("socket dropped, cursor=%d, sync=30/30, strictly ascending, gaps=0, last=%d", cursor, prev)
}

func closed(t *testing.T, c *websocket.Conn, reason string, code websocket.StatusCode) {
	t.Helper()
	for {
		f := read(t, c)
		if f.GetForceResync().GetReason() == reason {
			break
		}
		if f.GetTyping() == nil {
			t.Fatalf("expected ForceResync(%s), got %T", reason, f.Payload)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, _, err := c.Read(ctx)
	if websocket.CloseStatus(err) != code {
		t.Fatalf("expected %d, got %v", code, err)
	}
}

func slowConsumer(t *testing.T) {
	a := login(t, "consumer")
	fast := connect(t, a, false)
	slow := connect(t, a, true)
	nc, err := nats.Connect(nats.DefaultURL)
	check(t, err)
	defer nc.Close()
	// Both sockets share a subscription. Pace by receipt on the healthy peer.
	payload := &pb.TypingBroadcast{ChannelId: channel, DisplayName: strings.Repeat("x", 64<<10)}
	frame := &pb.ServerFrame{Payload: &pb.ServerFrame_Typing{Typing: payload}}
	for i := 1; i <= 512; i++ {
		payload.UserId = int64(i)
		b, err := proto.Marshal(frame)
		check(t, err)
		check(t, nc.Publish(natsub.UserDirect(a.User.Id), b))
		if read(t, fast).GetTyping().GetUserId() != int64(i) {
			t.Fatal("healthy peer missed frame")
		}
		if i%8 != 0 {
			continue
		}
		resp, err := client.Get("http://127.0.0.1:8081/metrics")
		check(t, err)
		metrics, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		check(t, err)
		if strings.Contains(string(metrics), "gateway_dropped_slow_consumers_total 1\n") {
			closed(t, slow, "slow_consumer", 4008)
			delivered(t, fast, send(t, a))
			t.Logf("healthy peer %d/%d frames + live message, slow peer ForceResync(slow_consumer) close=4008", i, i)
			return
		}
	}
	t.Fatal("slow peer never overflowed")
}

func drain(t *testing.T) {
	a := login(t, "drain")
	first, second := connect(t, a, false), connect(t, a, false)
	id := os.Getenv("GATEWAY_ID")
	docker(t, "kill", "--signal=SIGTERM", id)
	closed(t, first, "server_shutdown", 1001)
	closed(t, second, "server_shutdown", 1001)
	if status := docker(t, "wait", id); status != "0" {
		t.Fatalf("gateway exit %s", status)
	}
	t.Log("SIGTERM ForceResync(server_shutdown)=2/2, close=1001, gateway exit=0")
}

func TestChaos(t *testing.T) {
	if os.Getenv("GATEWAY_ID") == "" {
		t.Skip("use run_chaos_drills.sh")
	}
	t.Run("1_broker", broker)
	t.Run("2_valkey", valkey)
	t.Run("3_reconnect", reconnect)
	t.Run("4_slow", slowConsumer)
	t.Run("4_drain", drain)
}
