package outbox

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

var quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))

// ---------------------------------------------------------------------------
// Fakes

type fakeStore struct {
	mu        sync.Mutex
	rows      []Row
	published map[int64]int // id -> times marked
	fetches   []int         // rows returned per fetch
	marks     [][]int64
	fetchErrs int // fail this many FetchPending calls
	markErrs  int // fail this many MarkPublished calls
}

func newFakeStore() *fakeStore { return &fakeStore{published: make(map[int64]int)} }

func (s *fakeStore) add(rows ...Row) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = append(s.rows, rows...)
	slices.SortFunc(s.rows, func(a, b Row) int { return int(a.ID - b.ID) })
}

func (s *fakeStore) FetchPending(_ context.Context, limit int) ([]Row, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetchErrs > 0 {
		s.fetchErrs--
		s.fetches = append(s.fetches, -1)
		return nil, errors.New("db down")
	}
	var out []Row
	for _, r := range s.rows {
		if s.published[r.ID] == 0 {
			out = append(out, r)
			if len(out) == limit {
				break
			}
		}
	}
	s.fetches = append(s.fetches, len(out))
	return out, nil
}

func (s *fakeStore) MarkPublished(ctx context.Context, ids []int64) error {
	if err := ctx.Err(); err != nil {
		return err // the relay must detach this call from a cancelled Run ctx
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.markErrs > 0 {
		s.markErrs--
		return errors.New("db down")
	}
	s.marks = append(s.marks, slices.Clone(ids))
	for _, id := range ids {
		s.published[id]++
	}
	return nil
}

func (s *fakeStore) pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.rows {
		if s.published[r.ID] == 0 {
			n++
		}
	}
	return n
}

func (s *fakeStore) markSizes() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int, len(s.marks))
	for i, m := range s.marks {
		out[i] = len(m)
	}
	return out
}

type pubCall struct {
	Subject string
	Payload string
	At      time.Time
}

type fakePublisher struct {
	mu    sync.Mutex
	calls []pubCall
	ok    []pubCall
	// fail decides per call; nil means success.
	fail func(subject, payload string, attempt int) error
	// block makes Publish wait for ctx cancellation on this payload.
	block   string
	blocked chan struct{}
}

func (p *fakePublisher) Publish(ctx context.Context, subject string, payload []byte, opts ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	if len(opts) != 1 {
		return nil, fmt.Errorf("want exactly the WithMsgID option, got %d options", len(opts))
	}
	p.mu.Lock()
	c := pubCall{Subject: subject, Payload: string(payload), At: time.Now()}
	p.calls = append(p.calls, c)
	attempt := 0
	for _, prev := range p.calls {
		if prev.Payload == c.Payload {
			attempt++
		}
	}
	fail, block, blocked := p.fail, p.block, p.blocked
	p.mu.Unlock()

	if block != "" && c.Payload == block {
		if blocked != nil {
			close(blocked)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if fail != nil {
		if err := fail(subject, c.Payload, attempt); err != nil {
			return nil, err
		}
	}
	p.mu.Lock()
	p.ok = append(p.ok, c)
	p.mu.Unlock()
	return &jetstream.PubAck{Stream: "TEST"}, nil
}

func (p *fakePublisher) okPayloads() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.ok))
	for i, c := range p.ok {
		out[i] = c.Payload
	}
	return out
}

func (p *fakePublisher) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *fakePublisher) callTimes() []time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]time.Time, len(p.calls))
	for i, c := range p.calls {
		out[i] = c.At
	}
	return out
}

func rowsFor(subject string, ids ...int64) []Row {
	out := make([]Row, len(ids))
	for i, id := range ids {
		out[i] = Row{ID: id, Subject: subject, Payload: []byte("p" + strconv.FormatInt(id, 10))}
	}
	return out
}

// startRelay runs r in the current synctest bubble and returns a stop func
// that cancels it and waits for Run to return.
func startRelay(t *testing.T, r *Relay) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// ---------------------------------------------------------------------------
// Relay behaviour

func TestMsgID(t *testing.T) {
	if got := MsgID(1234567890123); got != "outbox-1234567890123" {
		t.Fatalf("MsgID = %q", got)
	}
}

func TestRelayDrainsBacklogInBatchesOf200(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newFakeStore()
		ids := make([]int64, 450)
		for i := range ids {
			ids[i] = int64(i + 1)
		}
		store.add(rowsFor("jsr.chan.1.msg", ids...)...)
		pub := &fakePublisher{}
		r := New(store, pub, Options{Logger: quietLog})

		stop := startRelay(t, r)
		synctest.Wait() // the first cycle runs at once and drains everything
		stop()

		if got := store.markSizes(); !slices.Equal(got, []int{200, 200, 50}) {
			t.Fatalf("mark batch sizes = %v, want [200 200 50]", got)
		}
		if got := store.fetches[:3]; !slices.Equal(got, []int{200, 200, 50}) {
			t.Fatalf("fetch sizes = %v, want [200 200 50 ...]", store.fetches)
		}
		got := pub.okPayloads()
		if len(got) != 450 {
			t.Fatalf("published %d rows, want 450", len(got))
		}
		for i, p := range got {
			if want := "p" + strconv.Itoa(i+1); p != want {
				t.Fatalf("publish #%d = %q, want %q (ID order)", i, p, want)
			}
		}
		if s := r.Stats(); s.Published != 450 || s.Errors != 0 {
			t.Fatalf("stats = %+v", s)
		}
	})
}

func TestRelayPollsEvery50ms(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newFakeStore()
		pub := &fakePublisher{}
		r := New(store, pub, Options{Logger: quietLog})
		stop := startRelay(t, r)
		defer stop()
		synctest.Wait() // initial empty poll done; next poll at +50ms

		store.add(rowsFor("s", 1)...) // committed without a wake signal
		time.Sleep(DefaultPollInterval - time.Millisecond)
		synctest.Wait()
		if n := len(pub.okPayloads()); n != 0 {
			t.Fatalf("published %d rows before the poll interval elapsed", n)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if got := pub.okPayloads(); !slices.Equal(got, []string{"p1"}) {
			t.Fatalf("after one interval published %v, want [p1]", got)
		}
	})
}

func TestRelayWakePublishesImmediately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newFakeStore()
		pub := &fakePublisher{}
		wake := make(chan struct{}, 1)
		r := New(store, pub, Options{PollInterval: time.Hour, Wake: wake, Logger: quietLog})
		stop := startRelay(t, r)
		defer stop()
		synctest.Wait()

		start := time.Now()
		store.add(rowsFor("s", 7)...)
		Notify(r.WakeCh())
		synctest.Wait()
		if got := pub.okPayloads(); !slices.Equal(got, []string{"p7"}) {
			t.Fatalf("published %v after wake, want [p7]", got)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("wake-up took %v of (fake) time, want 0", elapsed)
		}
	})
}

func TestWakeNeverBlocks(t *testing.T) {
	r := New(newFakeStore(), &fakePublisher{}, Options{})
	done := make(chan struct{})
	go func() {
		for range 1000 {
			r.Wake() // nobody is receiving; must coalesce, not block
		}
		Notify(nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wake blocked")
	}
	if got := cap(r.wake); got != 1 {
		t.Fatalf("wake channel capacity = %d, want 1", got)
	}
}

func TestRelayHoldsBackSubjectAfterFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newFakeStore()
		store.add(Row{ID: 1, Subject: "A", Payload: []byte("p1")},
			Row{ID: 2, Subject: "B", Payload: []byte("p2")},
			Row{ID: 3, Subject: "A", Payload: []byte("p3")},
			Row{ID: 4, Subject: "C", Payload: []byte("p4")})
		pub := &fakePublisher{fail: func(_, payload string, attempt int) error {
			if payload == "p1" && attempt == 1 {
				return errors.New("nats timeout")
			}
			return nil
		}}
		r := New(store, pub, Options{Logger: quietLog})
		stop := startRelay(t, r)
		defer stop()

		synctest.Wait()
		if got := pub.okPayloads(); !slices.Equal(got, []string{"p2", "p4"}) {
			t.Fatalf("first cycle published %v, want [p2 p4] (A held back behind failed p1)", got)
		}
		if r.ErrorCount() != 1 {
			t.Fatalf("ErrorCount = %d, want 1", r.ErrorCount())
		}

		time.Sleep(DefaultPollInterval) // first backoff step equals the interval
		synctest.Wait()
		if got := pub.okPayloads(); !slices.Equal(got, []string{"p2", "p4", "p1", "p3"}) {
			t.Fatalf("after retry published %v, want [p2 p4 p1 p3]", got)
		}
		if store.pending() != 0 || r.PublishedCount() != 4 {
			t.Fatalf("pending = %d, published = %d", store.pending(), r.PublishedCount())
		}
	})
}

func TestRelayBacksOffWhileNATSIsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newFakeStore()
		for i := int64(1); i <= 10; i++ {
			store.add(Row{ID: i, Subject: "s" + strconv.FormatInt(i, 10), Payload: []byte("x")})
		}
		pub := &fakePublisher{fail: func(string, string, int) error { return nats.ErrNoResponders }}
		r := New(store, pub, Options{Logger: quietLog})
		stop := startRelay(t, r)
		defer stop()
		start := time.Now()

		synctest.Wait()
		if n := pub.callCount(); n != maxBatchFailures {
			t.Fatalf("first cycle made %d publish attempts, want %d (batch aborted)", n, maxBatchFailures)
		}
		r.Wake() // ignored during backoff
		synctest.Wait()
		if n := pub.callCount(); n != maxBatchFailures {
			t.Fatalf("wake during backoff triggered %d extra attempts", n-maxBatchFailures)
		}

		time.Sleep(time.Second)
		synctest.Wait()
		// Cycles at 0, 50, 150, 350, 750ms: backoff doubles from the interval.
		var cycles []time.Duration
		times := pub.callTimes()
		for i := 0; i < len(times); i += maxBatchFailures {
			cycles = append(cycles, times[i].Sub(start))
		}
		want := []time.Duration{0, 50 * time.Millisecond, 150 * time.Millisecond, 350 * time.Millisecond, 750 * time.Millisecond}
		if !slices.Equal(cycles, want) {
			t.Fatalf("cycle start offsets = %v, want %v", cycles, want)
		}
		if got := r.ErrorCount(); got != uint64(len(times)) {
			t.Fatalf("ErrorCount = %d, want %d", got, len(times))
		}

		pub.mu.Lock()
		pub.fail = nil // NATS recovers
		pub.mu.Unlock()
		time.Sleep(DefaultMaxBackoff)
		synctest.Wait()
		if store.pending() != 0 {
			t.Fatalf("%d rows still pending after recovery", store.pending())
		}
	})
}

func TestRelayRecoversFromFetchError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newFakeStore()
		store.fetchErrs = 1
		store.add(rowsFor("s", 1, 2)...)
		pub := &fakePublisher{}
		r := New(store, pub, Options{Logger: quietLog})
		stop := startRelay(t, r)
		defer stop()

		synctest.Wait()
		if r.ErrorCount() != 1 || len(pub.okPayloads()) != 0 {
			t.Fatalf("after failed fetch: errors=%d published=%v", r.ErrorCount(), pub.okPayloads())
		}
		time.Sleep(DefaultPollInterval)
		synctest.Wait()
		if got := pub.okPayloads(); !slices.Equal(got, []string{"p1", "p2"}) {
			t.Fatalf("published %v, want [p1 p2]", got)
		}
	})
}

func TestRelayRepublishesWhenMarkFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newFakeStore()
		store.markErrs = 1
		store.add(rowsFor("s", 1, 2)...)
		pub := &fakePublisher{}
		r := New(store, pub, Options{Logger: quietLog})
		stop := startRelay(t, r)
		defer stop()

		synctest.Wait()
		time.Sleep(DefaultPollInterval)
		synctest.Wait()
		// At-least-once: the rows go out again with the same Nats-Msg-Id,
		// which JetStream de-duplicates (see TestJetStreamPublishSetsMsgID).
		if got := pub.okPayloads(); !slices.Equal(got, []string{"p1", "p2", "p1", "p2"}) {
			t.Fatalf("published %v, want each row twice", got)
		}
		if r.PublishedCount() != 2 || r.ErrorCount() != 1 || store.pending() != 0 {
			t.Fatalf("published=%d errors=%d pending=%d", r.PublishedCount(), r.ErrorCount(), store.pending())
		}
	})
}

func TestRelayGracefulShutdownMarksDeliveredRows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := newFakeStore()
		store.add(rowsFor("s", 1, 2, 3)...)
		blocked := make(chan struct{})
		pub := &fakePublisher{block: "p2", blocked: blocked}
		r := New(store, pub, Options{PublishTimeout: time.Hour, Logger: quietLog})

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.Run(ctx)
		}()
		<-blocked // p1 published, p2 in flight
		cancel()
		<-done // Run returns promptly once cancelled

		store.mu.Lock()
		defer store.mu.Unlock()
		if store.published[1] != 1 || store.published[2] != 0 || store.published[3] != 0 {
			t.Fatalf("published marks = %v, want only row 1", store.published)
		}
		if r.PublishedCount() != 1 || r.ErrorCount() != 0 {
			t.Fatalf("published=%d errors=%d; shutdown must not count as an error", r.PublishedCount(), r.ErrorCount())
		}
	})
}

func TestRelayStopsWhenIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := New(newFakeStore(), &fakePublisher{}, Options{Logger: quietLog})
		stop := startRelay(t, r)
		synctest.Wait()
		stop() // returns only if Run exits
	})
}

func TestRelayRunTwicePanics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := New(newFakeStore(), &fakePublisher{}, Options{Logger: quietLog})
		stop := startRelay(t, r)
		defer stop()
		synctest.Wait()
		defer func() {
			if recover() == nil {
				t.Fatal("second Run did not panic")
			}
		}()
		r.Run(context.Background())
	})
}

func TestNewDefaults(t *testing.T) {
	r := New(newFakeStore(), &fakePublisher{}, Options{})
	if r.interval != 50*time.Millisecond || r.batchSize != 200 || r.pubTimeout != DefaultPublishTimeout ||
		r.maxBackoff != DefaultMaxBackoff || cap(r.wake) != 1 {
		t.Fatalf("defaults: interval=%v batch=%d timeout=%v backoff=%v wakecap=%d",
			r.interval, r.batchSize, r.pubTimeout, r.maxBackoff, cap(r.wake))
	}
}

func TestPGStoreSQL(t *testing.T) {
	// The relay's contract with PostgreSQL, pinned so it cannot drift from
	// the idx_outbox_pending partial index.
	if !strings.Contains(fetchPendingSQL, "WHERE published_at IS NULL ORDER BY id ASC LIMIT $1") {
		t.Fatalf("fetch SQL = %q", fetchPendingSQL)
	}
	if !strings.HasPrefix(markPublishedSQL, "UPDATE event_outbox SET published_at = now() WHERE id = ANY($1)") {
		t.Fatalf("mark SQL = %q", markPublishedSQL)
	}
}

// ---------------------------------------------------------------------------
// Wire-level JetStream test against a minimal NATS protocol server.

type wireMsg struct {
	Subject string
	MsgID   string
	Payload string
}

// fakeJetStream speaks enough of the NATS client protocol for nats.go to
// connect and for jetstream.Publish to receive PubAcks. Like a real stream
// with a duplicate window, it stores each Nats-Msg-Id once and acknowledges
// repeats with "duplicate": true.
type fakeJetStream struct {
	ln net.Listener

	mu       sync.Mutex
	received []wireMsg
	stored   []wireMsg
	seen     map[string]uint64
}

func newFakeJetStream(t *testing.T) *fakeJetStream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeJetStream{ln: ln, seen: make(map[string]uint64)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeJetStream) url() string { return "nats://" + f.ln.Addr().String() }

func (f *fakeJetStream) serve(c net.Conn) {
	defer c.Close()
	w := bufio.NewWriter(c)
	send := func(s string) bool {
		_, err := w.WriteString(s)
		return err == nil && w.Flush() == nil
	}
	if !send(`INFO {"server_id":"FAKE","server_name":"fake","version":"2.11.0","proto":1,"headers":true,"max_payload":1048576,"jetstream":true}` + "\r\n") {
		return
	}
	subs := map[string]string{} // sid -> subject (may end in ".*" or ">")
	br := bufio.NewReader(c)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		fields := strings.Fields(strings.TrimRight(line, "\r\n"))
		if len(fields) == 0 {
			continue
		}
		switch strings.ToUpper(fields[0]) {
		case "PING":
			if !send("PONG\r\n") {
				return
			}
		case "SUB":
			subs[fields[len(fields)-1]] = fields[1]
		case "HPUB", "PUB":
			hpub := strings.EqualFold(fields[0], "HPUB")
			subject, reply := fields[1], ""
			sizes := fields[2:]
			if (hpub && len(sizes) == 3) || (!hpub && len(sizes) == 2) {
				reply, sizes = sizes[0], sizes[1:]
			}
			total, _ := strconv.Atoi(sizes[len(sizes)-1])
			hdrLen := 0
			if hpub {
				hdrLen, _ = strconv.Atoi(sizes[0])
			}
			buf := make([]byte, total+2)
			if _, err := io.ReadFull(br, buf); err != nil {
				return
			}
			msg := wireMsg{Subject: subject, Payload: string(buf[hdrLen:total])}
			for _, h := range strings.Split(string(buf[:hdrLen]), "\r\n") {
				if k, v, ok := strings.Cut(h, ":"); ok && strings.EqualFold(k, jetstream.MsgIDHeader) {
					msg.MsgID = strings.TrimSpace(v)
				}
			}
			ack := f.store(msg)
			if reply == "" {
				continue
			}
			for sid, pattern := range subs {
				if matchSubject(pattern, reply) {
					if !send(fmt.Sprintf("MSG %s %s %d\r\n%s\r\n", reply, sid, len(ack), ack)) {
						return
					}
					break
				}
			}
		}
	}
}

func (f *fakeJetStream) store(m wireMsg) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.received = append(f.received, m)
	if seq, dup := f.seen[m.MsgID]; dup && m.MsgID != "" {
		return fmt.Sprintf(`{"stream":"JSR_EVENTS","seq":%d,"duplicate":true}`, seq)
	}
	f.stored = append(f.stored, m)
	seq := uint64(len(f.stored))
	f.seen[m.MsgID] = seq
	return fmt.Sprintf(`{"stream":"JSR_EVENTS","seq":%d}`, seq)
}

func (f *fakeJetStream) snapshot() (received, stored []wireMsg) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.received), slices.Clone(f.stored)
}

func matchSubject(pattern, subject string) bool {
	if p, ok := strings.CutSuffix(pattern, ".*"); ok {
		rest, ok := strings.CutPrefix(subject, p+".")
		return ok && rest != "" && !strings.Contains(rest, ".")
	}
	if p, ok := strings.CutSuffix(pattern, ".>"); ok {
		return strings.HasPrefix(subject, p+".")
	}
	return pattern == subject
}

func TestJetStreamPublishSetsMsgIDAndDeduplicates(t *testing.T) {
	srv := newFakeJetStream(t)
	nc, err := nats.Connect(srv.url(), nats.NoReconnect(), nats.Timeout(5*time.Second))
	if err != nil {
		t.Fatalf("connect to fake NATS: %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}

	store := newFakeStore()
	store.markErrs = 1 // first batch is published but not marked: forces a re-publish
	store.add(
		Row{ID: 101, Subject: "jsr.chan.5.msg", Payload: []byte{0x12, 0x00}},
		Row{ID: 102, Subject: "jsr.notify.push", Payload: []byte("notify")},
		Row{ID: 103, Subject: "jsr.chan.5.msg", Payload: []byte("third")},
	)
	r := New(store, js, Options{PollInterval: 5 * time.Millisecond, Logger: quietLog})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for store.pending() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if store.pending() != 0 {
		t.Fatalf("%d rows still pending; errors=%d", store.pending(), r.ErrorCount())
	}

	received, stored := srv.snapshot()
	want := []wireMsg{
		{Subject: "jsr.chan.5.msg", MsgID: "outbox-101", Payload: "\x12\x00"},
		{Subject: "jsr.notify.push", MsgID: "outbox-102", Payload: "notify"},
		{Subject: "jsr.chan.5.msg", MsgID: "outbox-103", Payload: "third"},
	}
	if !slices.Equal(stored, want) {
		t.Fatalf("stream contents = %+v, want %+v", stored, want)
	}
	if len(received) != 2*len(want) {
		t.Fatalf("server received %d publishes, want %d (one re-publish per row)", len(received), 2*len(want))
	}
	if !slices.Equal(received[3:], want) {
		t.Fatalf("re-published %+v, want same Nats-Msg-Ids %+v", received[3:], want)
	}
	if r.PublishedCount() != 3 {
		t.Fatalf("PublishedCount = %d, want 3", r.PublishedCount())
	}
}
