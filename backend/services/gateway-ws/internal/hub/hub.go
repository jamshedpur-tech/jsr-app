// Package hub multiplexes binary ServerFrames from NATS onto local WebSockets.
package hub

import (
	"context"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

type topic struct {
	members     map[*conn]struct{}
	unsubscribe func() error
}

// JetStream deduplicates storage, but core NATS still delivers publish retries.
// NATS serializes callbacks per subscription, so each ring has a single owner.
type recentMessages struct {
	ids  [256]int64
	next int
}

func (r *recentMessages) duplicate(data []byte) bool {
	var frame pb.ServerFrame
	if proto.Unmarshal(data, &frame) != nil {
		return false
	}
	id := frame.GetMessageCreated().GetMessage().GetId()
	if id == 0 {
		return false
	}
	if slices.Contains(r.ids[:], id) {
		return true
	}
	r.ids[r.next] = id
	r.next = (r.next + 1) % len(r.ids)
	return false
}

type typingKey struct{ user, channel int64 }

type Hub struct {
	verifier  *pkgauth.Verifier
	core      string
	subscribe func(string, nats.MsgHandler) (func() error, error)
	publish   func(string, []byte) error
	dropped   atomic.Uint64

	mu       sync.RWMutex
	topics   map[string]*topic
	typing   map[typingKey]time.Time
	users    map[int64]int
	clients  map[*conn]context.CancelFunc // non-nil while awaiting authentication
	draining bool
	sessions sync.WaitGroup
}

func New(v *pkgauth.Verifier, nc *nats.Conn, core string) *Hub {
	return &Hub{
		verifier: v,
		core:     strings.TrimRight(core, "/"),
		subscribe: func(subject string, fn nats.MsgHandler) (func() error, error) {
			s, err := nc.Subscribe(subject, fn)
			if err != nil {
				return nil, err
			}
			return s.Unsubscribe, nil
		},
		publish: nc.Publish,
		topics:  make(map[string]*topic),
		typing:  make(map[typingKey]time.Time),
		users:   make(map[int64]int),
		clients: make(map[*conn]context.CancelFunc),
	}
}

// Serialize first subscribe and last unsubscribe. The callback captures its own
// generation of the topic so queued callbacks cannot reach later subscribers.
func (h *Hub) join(c *conn, subject string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.topics[subject]
	if t == nil {
		t = &topic{members: make(map[*conn]struct{})}
		var recent *recentMessages
		if strings.HasSuffix(subject, ".msg") {
			recent = new(recentMessages)
		}
		stop, err := h.subscribe(subject, func(m *nats.Msg) {
			if recent != nil && recent.duplicate(m.Data) {
				return
			}
			h.mu.RLock()
			defer h.mu.RUnlock()
			for member := range t.members {
				member.enqueue(m.Data)
			}
		})
		if err != nil {
			return err
		}
		t.unsubscribe = stop
		h.topics[subject] = t
	}
	t.members[c] = struct{}{}
	c.subjects[subject] = struct{}{}
	return nil
}

func (h *Hub) leave(c *conn, subject string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(c.subjects, subject)
	t := h.topics[subject]
	if t == nil {
		return
	}
	delete(t.members, c)
	if len(t.members) == 0 {
		if err := t.unsubscribe(); err != nil {
			log.Printf("NATS unsubscribe: %v", err)
		}
		delete(h.topics, subject)
	}
}

func (h *Hub) pulse(c *conn, id int64) error {
	key := typingKey{c.claims.UserID, id}
	h.mu.Lock()
	now := time.Now()
	if now.Sub(h.typing[key]) < 3*time.Second {
		h.mu.Unlock()
		return nil
	}
	h.typing[key] = now
	h.mu.Unlock()
	pulse := &pb.TypingBroadcast{UserId: key.user, ChannelId: id, DisplayName: c.claims.Handle}
	frame := &pb.ServerFrame{Payload: &pb.ServerFrame_Typing{Typing: pulse}}
	return h.publish(natsub.ChannelMsg(id), encode(frame))
}

func (h *Hub) register(c *conn, cancel context.CancelFunc) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.draining {
		return false
	}
	h.clients[c] = cancel
	h.sessions.Add(1)
	return true
}

func (h *Hub) activate(c *conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.draining {
		return false
	}
	h.clients[c] = nil
	h.users[c.claims.UserID]++
	return true
}

func (h *Hub) remove(c *conn) {
	for subject := range c.subjects {
		h.leave(c, subject)
	}
	h.mu.Lock()
	if h.clients[c] == nil {
		id := c.claims.UserID
		h.users[id]--
		if h.users[id] == 0 {
			delete(h.users, id)
		}
	}
	delete(h.clients, c)
	h.mu.Unlock()
	h.sessions.Done()
}

func (h *Hub) Ready() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return !h.draining
}

func (h *Hub) Metrics(w http.ResponseWriter, _ *http.Request) {
	h.mu.RLock()
	clients, subs := len(h.clients), len(h.topics)
	h.mu.RUnlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintf(w, "gateway_active_connections %d\ngateway_active_nats_subscriptions %d\ngateway_dropped_slow_consumers_total %d\n", clients, subs, h.dropped.Load())
}

// Drain includes hijacked sockets, which http.Server.Shutdown does not wait for.
func (h *Hub) Drain(ctx context.Context) error {
	h.mu.Lock()
	h.draining = true
	for c, cancel := range h.clients {
		if cancel != nil {
			cancel()
			continue
		}
		c.stop(websocket.StatusGoingAway, "server_shutdown", rand.Uint32N(3001))
	}
	h.mu.Unlock()
	done := make(chan struct{})
	go func() { h.sessions.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
