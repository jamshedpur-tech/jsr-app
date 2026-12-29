// Package coalesce groups rapid notification bursts per (user, channel) so a
// recipient gets one push per window instead of one per message.
//
// The first notification for a key opens a fixed window (DefaultWindow, 2s).
// Every notification for the same key that arrives before the window closes
// is merged into the same Group. When the window closes, the Group is handed
// to the FlushFunc exactly once. Run flushes every open window when its
// context is cancelled, so a graceful shutdown never drops buffered work.
package coalesce

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"
)

// Defaults for Options.
const (
	DefaultWindow         = 2 * time.Second
	DefaultFlushTimeout   = 10 * time.Second
	DefaultMaxConcurrency = 16
	DefaultMaxSenderNames = 5
)

// MaxBodyBytes caps latest_body in the push payload. FCM data messages are
// limited to 4 KB in total.
const MaxBodyBytes = 512

// ErrClosed is returned by Add once shutdown has started.
var ErrClosed = errors.New("coalesce: closed")

// Notification is one per-recipient notification event.
type Notification struct {
	Kind        string
	UserID      int64
	ChannelID   int64
	CommunityID int64
	MessageID   int64
	SenderName  string
	Body        string
}

// Group is the merged result of one window for one (user, channel).
type Group struct {
	Kind            string
	UserID          int64
	ChannelID       int64
	CommunityID     int64
	Count           int
	LatestMessageID int64
	LatestBody      string
	// SenderNames holds distinct sender names in first-seen order, capped
	// at Options.MaxSenderNames.
	SenderNames []string
}

// Payload returns the FCM data-only payload for g. All values are strings,
// as FCM requires.
func (g Group) Payload() map[string]string {
	names := g.SenderNames
	if names == nil {
		names = []string{}
	}
	namesJSON, _ := json.Marshal(names) // []string never fails to marshal
	return map[string]string{
		"type":              g.Kind,
		"count":             strconv.Itoa(g.Count),
		"latest_body":       truncateUTF8(g.LatestBody, MaxBodyBytes),
		"sender_names":      string(namesJSON),
		"channel_id":        strconv.FormatInt(g.ChannelID, 10),
		"community_id":      strconv.FormatInt(g.CommunityID, 10),
		"latest_message_id": strconv.FormatInt(g.LatestMessageID, 10),
	}
}

// CollapseKey lets the device replace an older undelivered push for the
// same channel with a newer one.
func (g Group) CollapseKey() string {
	return "c" + strconv.FormatInt(g.ChannelID, 10)
}

// FlushFunc delivers one Group. It runs on its own goroutine with a context
// bounded by Options.FlushTimeout.
type FlushFunc func(ctx context.Context, g Group) error

// DoneFunc is called once the notification it was registered with has been
// flushed, with the FlushFunc result.
type DoneFunc func(err error)

// Options configures a Coalescer. Zero values select the defaults.
type Options struct {
	Window         time.Duration
	FlushTimeout   time.Duration
	MaxConcurrency int
	MaxSenderNames int
}

type key struct {
	userID, channelID int64
}

type entry struct {
	group Group
	seen  map[int64]struct{} // message IDs already counted
	dones []DoneFunc
	timer *time.Timer
}

// Coalescer buffers notifications. It is safe for concurrent use.
type Coalescer struct {
	flush        FlushFunc
	window       time.Duration
	flushTimeout time.Duration
	maxNames     int
	sem          chan struct{}

	mu      sync.Mutex
	entries map[key]*entry
	closed  bool

	// inflight counts entries that exist or are being flushed.
	inflight sync.WaitGroup
}

// New returns a Coalescer that hands every closed window to flush.
func New(flush FlushFunc, opts Options) *Coalescer {
	if flush == nil {
		panic("coalesce: nil FlushFunc")
	}
	if opts.Window <= 0 {
		opts.Window = DefaultWindow
	}
	if opts.FlushTimeout <= 0 {
		opts.FlushTimeout = DefaultFlushTimeout
	}
	if opts.MaxConcurrency <= 0 {
		opts.MaxConcurrency = DefaultMaxConcurrency
	}
	if opts.MaxSenderNames <= 0 {
		opts.MaxSenderNames = DefaultMaxSenderNames
	}
	return &Coalescer{
		flush:        flush,
		window:       opts.Window,
		flushTimeout: opts.FlushTimeout,
		maxNames:     opts.MaxSenderNames,
		sem:          make(chan struct{}, opts.MaxConcurrency),
		entries:      make(map[key]*entry),
	}
}

// Window returns the configured coalescing window.
func (c *Coalescer) Window() time.Duration { return c.window }

// Add merges n into the open window for (n.UserID, n.ChannelID), opening a
// new window if none exists. done, if non-nil, is called after that window
// is flushed. Add returns ErrClosed once shutdown has started; done is not
// called in that case.
func (c *Coalescer) Add(n Notification, done DoneFunc) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	k := key{n.UserID, n.ChannelID}
	e, ok := c.entries[k]
	if !ok {
		e = &entry{
			group: Group{UserID: n.UserID, ChannelID: n.ChannelID},
			seen:  make(map[int64]struct{}, 4),
		}
		c.entries[k] = e
		c.inflight.Add(1)
		e.timer = time.AfterFunc(c.window, func() { c.fire(k, e) })
	}
	c.merge(e, n)
	if done != nil {
		e.dones = append(e.dones, done)
	}
	return nil
}

// merge folds n into e. Caller holds c.mu.
func (c *Coalescer) merge(e *entry, n Notification) {
	g := &e.group
	if _, dup := e.seen[n.MessageID]; dup {
		return // redelivered message; already counted
	}
	e.seen[n.MessageID] = struct{}{}
	g.Count++
	// Snowflake IDs are time ordered; keep the newest message even if
	// events arrive out of order (e.g. after a redelivery).
	if g.Count == 1 || n.MessageID > g.LatestMessageID {
		g.Kind = n.Kind
		g.CommunityID = n.CommunityID
		g.LatestMessageID = n.MessageID
		g.LatestBody = n.Body
	}
	if n.SenderName != "" && len(g.SenderNames) < c.maxNames {
		for _, s := range g.SenderNames {
			if s == n.SenderName {
				return
			}
		}
		g.SenderNames = append(g.SenderNames, n.SenderName)
	}
}

// Pending returns the number of open windows.
func (c *Coalescer) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// fire is the timer callback. Whoever removes e from the map (fire or Run's
// drain) owns its flush, so each window is flushed exactly once.
func (c *Coalescer) fire(k key, e *entry) {
	c.mu.Lock()
	if c.entries[k] != e {
		c.mu.Unlock()
		return
	}
	delete(c.entries, k)
	c.mu.Unlock()
	c.deliver(e)
}

func (c *Coalescer) deliver(e *entry) {
	defer c.inflight.Done()
	c.sem <- struct{}{}
	defer func() { <-c.sem }()

	ctx, cancel := context.WithTimeout(context.Background(), c.flushTimeout)
	defer cancel()
	err := c.safeFlush(ctx, e.group)
	for _, done := range e.dones {
		done(err)
	}
}

func (c *Coalescer) safeFlush(ctx context.Context, g Group) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("coalesce: flush panic: %v", v)
		}
	}()
	return c.flush(ctx, g)
}

// Run blocks until ctx is cancelled, then stops accepting notifications,
// flushes every open window immediately and waits for all flushes
// (including ones already started by timers) to finish.
func (c *Coalescer) Run(ctx context.Context) {
	<-ctx.Done()
	c.Drain()
}

// Drain is the shutdown step of Run, exposed for callers that do not use a
// context. It is idempotent.
func (c *Coalescer) Drain() {
	c.mu.Lock()
	c.closed = true
	pending := make([]*entry, 0, len(c.entries))
	for k, e := range c.entries {
		pending = append(pending, e)
		delete(c.entries, k)
	}
	c.mu.Unlock()

	for _, e := range pending {
		e.timer.Stop() // a fire already in progress finds its entry gone
		go c.deliver(e)
	}
	c.inflight.Wait()
}

// truncateUTF8 shortens s to at most n bytes without splitting a rune.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
