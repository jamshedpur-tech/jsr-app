package hub

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"google.golang.org/protobuf/proto"
)

const heartbeat = 30 * time.Second

type socket interface {
	Read(context.Context) (websocket.MessageType, []byte, error)
	Write(context.Context, websocket.MessageType, []byte) error
	Ping(context.Context) error
	Close(websocket.StatusCode, string) error
	CloseNow() error
}

type shutdown struct {
	code   websocket.StatusCode
	reason string
	retry  uint32
}

type conn struct {
	h        *Hub
	ws       socket
	claims   pkgauth.Claims
	token    string
	subjects map[string]struct{} // owned by reader until it exits
	send     chan []byte
	terminal chan shutdown
	once     sync.Once
	activity chan struct{}
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || q.Has("token") || q.Has("access_token") {
		http.Error(w, "invalid query", http.StatusBadRequest)
		return
	}
	if !h.Ready() {
		http.Error(w, "draining", http.StatusServiceUnavailable)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(1 << 20)
	h.newConn(ws).run(r.Context())
}

func (h *Hub) newConn(ws socket) *conn {
	return &conn{
		h: h, ws: ws,
		subjects: make(map[string]struct{}),
		send:     make(chan []byte, 64),
		terminal: make(chan shutdown, 1),
		activity: make(chan struct{}, 1),
	}
}

func (c *conn) run(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if !c.h.register(c, cancel) {
		c.ws.CloseNow()
		return
	}
	defer c.h.remove(c)
	defer c.ws.CloseNow()
	if !c.authenticate(ctx) {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		c.read(ctx)
	}()
	c.writeLoop(ctx, cancel)
	cancel()
	<-done
}

func (c *conn) authenticate(parent context.Context) bool {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	kind, data, err := c.ws.Read(ctx)
	if err != nil {
		return false
	}
	f := new(pb.ClientFrame)
	if kind != websocket.MessageBinary || proto.Unmarshal(data, f) != nil || f.GetAuth() == nil {
		c.ws.Close(websocket.StatusPolicyViolation, "binary authentication required")
		return false
	}
	a := f.GetAuth()
	c.token = a.AccessToken
	c.claims, err = c.h.verifier.VerifyAccessToken(c.token)
	if err != nil || (a.DeviceId != "" && a.DeviceId != c.claims.DeviceID) {
		c.ws.Close(websocket.StatusPolicyViolation, "invalid credentials")
		return false
	}
	// Establish direct delivery before advertising the session as ready.
	if err := c.h.join(c, natsub.UserDirect(c.claims.UserID)); err != nil {
		c.ws.Close(websocket.StatusInternalError, "subscribe failed")
		return false
	}
	if !c.h.activate(c) {
		return false
	}
	ok := &pb.AuthOk{UserId: c.claims.UserID, ServerTimeMs: time.Now().UnixMilli(), HeartbeatIntervalMs: uint32(heartbeat.Milliseconds())}
	return ctx.Err() == nil && c.ws.Write(ctx, websocket.MessageBinary, encode(&pb.ServerFrame{Payload: &pb.ServerFrame_AuthOk{AuthOk: ok}})) == nil
}

// Only locally constructed frames with validated UTF-8 are encoded here.
func encode(f *pb.ServerFrame) []byte {
	data, err := proto.Marshal(f)
	if err != nil {
		panic(err)
	}
	return data
}

func (c *conn) enqueue(data []byte) {
	select {
	case c.send <- data:
	default:
		c.stop(4008, "slow_consumer", 1000)
	}
}

// Reserve a separate control slot so a saturated data queue cannot block NATS.
func (c *conn) stop(code websocket.StatusCode, reason string, retry uint32) {
	c.once.Do(func() {
		if code == 4008 {
			c.h.dropped.Add(1)
		}
		c.terminal <- shutdown{code, reason, retry}
	})
}

func (c *conn) write(ctx context.Context, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageBinary, data)
}

func (c *conn) resync(ctx context.Context, cancel context.CancelFunc, s shutdown) {
	// Bound the close handshake even if the peer never responds.
	timer := time.AfterFunc(2*time.Second, cancel)
	defer timer.Stop()
	c.write(ctx, encode(&pb.ServerFrame{Payload: &pb.ServerFrame_ForceResync{ForceResync: &pb.ForceResync{Reason: s.reason, RetryAfterMs: s.retry}}}))
	c.ws.Close(s.code, s.reason)
}

func (c *conn) alive() {
	select {
	case c.activity <- struct{}{}:
	default:
	}
}

func (c *conn) ping(ctx context.Context) {
	// Ping waits for a control pong. Keep the writer available for fanout and drain.
	ctx, cancel := context.WithTimeout(ctx, heartbeat)
	defer cancel()
	if c.ws.Ping(ctx) == nil {
		c.alive()
	}
}

func (c *conn) writeLoop(ctx context.Context, cancel context.CancelFunc) {
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	idle := time.NewTimer(45 * time.Second)
	defer idle.Stop()
	expiry := time.NewTimer(time.Until(c.claims.ExpiresAt))
	defer expiry.Stop()
	for {
		select {
		case s := <-c.terminal:
			c.resync(ctx, cancel, s)
			return
		default:
		}
		select {
		case <-ctx.Done():
			return
		case <-expiry.C:
			c.resync(ctx, cancel, shutdown{websocket.StatusPolicyViolation, "token_expired", 0})
			return
		case <-idle.C:
			return
		case <-c.activity:
			idle.Reset(45 * time.Second)
		case <-ticker.C:
			go c.ping(ctx)
		case s := <-c.terminal:
			c.resync(ctx, cancel, s)
			return
		case data := <-c.send:
			if c.write(ctx, data) != nil {
				return
			}
		}
	}
}

func (c *conn) read(ctx context.Context) {
	for {
		kind, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		f := new(pb.ClientFrame)
		if kind != websocket.MessageBinary || proto.Unmarshal(data, f) != nil {
			c.ws.Close(websocket.StatusUnsupportedData, "binary ClientFrame required")
			return
		}
		c.alive()
		var status int
		switch p := f.Payload.(type) {
		case *pb.ClientFrame_Ping:
			pong := &pb.PongFrame{ClientTimeMs: p.Ping.ClientTimeMs, ServerTimeMs: time.Now().UnixMilli()}
			c.enqueue(encode(&pb.ServerFrame{Payload: &pb.ServerFrame_Pong{Pong: pong}}))
		case *pb.ClientFrame_Subscribe:
			status = c.replaceChannels(ctx, p.Subscribe.ChannelIds)
		case *pb.ClientFrame_SubscribeMap:
			status = c.subscribeMap(p.SubscribeMap.Region)
		case *pb.ClientFrame_UnsubscribeMap:
			status = c.unsubscribeMap(p.UnsubscribeMap.Region)
		case *pb.ClientFrame_Typing:
			id := p.Typing.ChannelId
			if _, ok := c.subjects[natsub.ChannelMsg(id)]; !ok {
				status = 403
			} else if c.h.pulse(c, id) != nil {
				status = 503
			}
		case *pb.ClientFrame_SendMessage:
			status = c.sendMessage(ctx, f.Seq, p.SendMessage)
		case *pb.ClientFrame_AckRead:
			status = c.ackRead(ctx, p.AckRead)
		default:
			status = 400
		}
		if status != 0 {
			c.sendError(f.Seq, status)
		}
	}
}
