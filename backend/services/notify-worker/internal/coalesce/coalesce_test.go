package coalesce

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// recorder is a FlushFunc that records every flushed group.
type recorder struct {
	mu     sync.Mutex
	groups []Group
	err    error
}

func (r *recorder) flush(_ context.Context, g Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.groups = append(r.groups, g)
	return r.err
}

func (r *recorder) snapshot() []Group {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.groups)
}

func mention(user, channel, msg int64, sender, body string) Notification {
	return Notification{Kind: "mention", UserID: user, ChannelID: channel, CommunityID: 77,
		MessageID: msg, SenderName: sender, Body: body}
}

// TestBurstMergedIntoOneGroup sends 8 messages within 1.5s and expects a
// single grouped flush exactly when the 2s window closes.
func TestBurstMergedIntoOneGroup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		c := New(rec.flush, Options{})
		senders := []string{"Ravi", "Anita", "Ravi", "Kabir", "Anita", "Ravi", "Meera", "Ravi"}
		start := time.Now()
		for i, s := range senders {
			if err := c.Add(mention(1, 10, int64(100+i), s, "msg "+s), nil); err != nil {
				t.Fatal(err)
			}
			time.Sleep(1500 * time.Millisecond / 8) // 8 messages within 1.5s
		}

		time.Sleep(DefaultWindow - time.Since(start) - time.Nanosecond)
		synctest.Wait()
		if n := len(rec.snapshot()); n != 0 {
			t.Fatalf("flushed %d groups before the window closed", n)
		}

		time.Sleep(time.Nanosecond)
		synctest.Wait()
		groups := rec.snapshot()
		if len(groups) != 1 {
			t.Fatalf("got %d groups, want 1", len(groups))
		}
		g := groups[0]
		want := Group{
			Kind: "mention", UserID: 1, ChannelID: 10, CommunityID: 77, Count: 8,
			LatestMessageID: 107, LatestBody: "msg Ravi",
			SenderNames: []string{"Ravi", "Anita", "Kabir", "Meera"},
		}
		if g.Kind != want.Kind || g.UserID != want.UserID || g.ChannelID != want.ChannelID ||
			g.CommunityID != want.CommunityID || g.Count != want.Count ||
			g.LatestMessageID != want.LatestMessageID || g.LatestBody != want.LatestBody ||
			!slices.Equal(g.SenderNames, want.SenderNames) {
			t.Fatalf("group = %+v\nwant    %+v", g, want)
		}
		if c.Pending() != 0 {
			t.Fatalf("pending = %d after flush", c.Pending())
		}

		// The next message opens a fresh window.
		if err := c.Add(mention(1, 10, 200, "Ravi", "later"), nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(DefaultWindow)
		synctest.Wait()
		groups = rec.snapshot()
		if len(groups) != 2 || groups[1].Count != 1 || groups[1].LatestMessageID != 200 {
			t.Fatalf("second window groups = %+v", groups)
		}
	})
}

func TestWindowIsConfigurable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		c := New(rec.flush, Options{Window: 50 * time.Millisecond})
		if c.Window() != 50*time.Millisecond {
			t.Fatalf("Window() = %v", c.Window())
		}
		_ = c.Add(mention(1, 1, 1, "a", "x"), nil)
		time.Sleep(50 * time.Millisecond)
		synctest.Wait()
		if len(rec.snapshot()) != 1 {
			t.Fatal("window of 50ms did not flush")
		}
	})
}

func TestKeysAreIndependent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		c := New(rec.flush, Options{})
		_ = c.Add(mention(1, 10, 1, "a", "x"), nil)
		_ = c.Add(mention(1, 11, 2, "a", "x"), nil) // same user, other channel
		_ = c.Add(mention(2, 10, 1, "a", "x"), nil) // other user, same channel
		_ = c.Add(mention(1, 10, 3, "b", "y"), nil)
		time.Sleep(DefaultWindow)
		synctest.Wait()

		counts := map[key]int{}
		for _, g := range rec.snapshot() {
			counts[key{g.UserID, g.ChannelID}] += g.Count
		}
		want := map[key]int{{1, 10}: 2, {1, 11}: 1, {2, 10}: 1}
		if len(counts) != len(want) {
			t.Fatalf("counts = %v, want %v", counts, want)
		}
		for k, n := range want {
			if counts[k] != n {
				t.Fatalf("counts = %v, want %v", counts, want)
			}
		}
	})
}

func TestDuplicateAndOutOfOrderMessages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		c := New(rec.flush, Options{MaxSenderNames: 2})
		_ = c.Add(mention(1, 1, 5, "a", "five"), nil)
		_ = c.Add(mention(1, 1, 9, "b", "nine"), nil)
		_ = c.Add(mention(1, 1, 7, "c", "seven"), nil) // older, arrives late
		_ = c.Add(mention(1, 1, 9, "b", "nine"), nil)  // redelivery
		time.Sleep(DefaultWindow)
		synctest.Wait()
		g := rec.snapshot()[0]
		if g.Count != 3 || g.LatestMessageID != 9 || g.LatestBody != "nine" {
			t.Fatalf("group = %+v", g)
		}
		if !slices.Equal(g.SenderNames, []string{"a", "b"}) {
			t.Fatalf("sender names = %v, want capped at 2", g.SenderNames)
		}
	})
}

func TestDoneCallbacksReceiveFlushResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boom := errors.New("boom")
		rec := &recorder{err: boom}
		c := New(rec.flush, Options{})
		var got []error
		var mu sync.Mutex
		done := func(err error) { mu.Lock(); got = append(got, err); mu.Unlock() }
		_ = c.Add(mention(1, 1, 1, "a", "x"), done)
		_ = c.Add(mention(1, 1, 2, "a", "x"), done)
		_ = c.Add(mention(1, 1, 3, "a", "x"), nil)
		time.Sleep(DefaultWindow)
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		if len(got) != 2 || !errors.Is(got[0], boom) || !errors.Is(got[1], boom) {
			t.Fatalf("done results = %v", got)
		}
	})
}

func TestFlushPanicIsReportedToDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New(func(context.Context, Group) error { panic("kaboom") }, Options{})
		errc := make(chan error, 1)
		_ = c.Add(mention(1, 1, 1, "a", "x"), func(err error) { errc <- err })
		time.Sleep(DefaultWindow)
		synctest.Wait()
		if err := <-errc; err == nil || !strings.Contains(err.Error(), "kaboom") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestFlushContextHasTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var deadline time.Time
		var ok bool
		c := New(func(ctx context.Context, _ Group) error {
			deadline, ok = ctx.Deadline()
			return nil
		}, Options{FlushTimeout: 3 * time.Second})
		_ = c.Add(mention(1, 1, 1, "a", "x"), nil)
		time.Sleep(DefaultWindow)
		synctest.Wait()
		if !ok || time.Until(deadline) != 3*time.Second {
			t.Fatalf("deadline ok=%v in %v, want 3s", ok, time.Until(deadline))
		}
	})
}

// TestGracefulDrainFlushesEverything cancels Run while windows are open and
// verifies every buffered notification is flushed before Run returns.
func TestGracefulDrainFlushesEverything(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		c := New(rec.flush, Options{Window: time.Hour})
		ctx, cancel := context.WithCancel(context.Background())
		returned := make(chan struct{})
		go func() { c.Run(ctx); close(returned) }()

		var done atomic.Int32
		for u := int64(1); u <= 50; u++ {
			for m := int64(1); m <= 3; m++ {
				if err := c.Add(mention(u, 5, m, "a", "x"), func(error) { done.Add(1) }); err != nil {
					t.Fatal(err)
				}
			}
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if len(rec.snapshot()) != 0 {
			t.Fatal("flushed before window or shutdown")
		}

		start := time.Now()
		cancel()
		<-returned
		if time.Since(start) != 0 {
			t.Fatalf("drain waited %v for timers", time.Since(start))
		}
		groups := rec.snapshot()
		total := 0
		for _, g := range groups {
			total += g.Count
		}
		if len(groups) != 50 || total != 150 || done.Load() != 150 {
			t.Fatalf("groups=%d total=%d done=%d, want 50/150/150", len(groups), total, done.Load())
		}
		if err := c.Add(mention(1, 1, 1, "a", "x"), nil); !errors.Is(err, ErrClosed) {
			t.Fatalf("Add after drain = %v, want ErrClosed", err)
		}
		c.Drain() // idempotent

		// Stopped timers must never flush again.
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if len(rec.snapshot()) != 50 {
			t.Fatal("timer flushed a drained window")
		}
	})
}

// TestDrainWaitsForInflightTimerFlush ensures Run does not return while a
// timer-triggered flush is still running.
func TestDrainWaitsForInflightTimerFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var finished atomic.Bool
		c := New(func(context.Context, Group) error {
			<-release
			finished.Store(true)
			return nil
		}, Options{})
		_ = c.Add(mention(1, 1, 1, "a", "x"), nil)
		time.Sleep(DefaultWindow)
		synctest.Wait() // flush is now blocked on release

		drained := make(chan struct{})
		go func() { c.Drain(); close(drained) }()
		synctest.Wait()
		select {
		case <-drained:
			t.Fatal("Drain returned before in-flight flush completed")
		default:
		}
		close(release)
		<-drained
		if !finished.Load() {
			t.Fatal("flush did not finish")
		}
	})
}

func TestMaxConcurrencyBoundsFlushes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var cur, peak atomic.Int32
		c := New(func(context.Context, Group) error {
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
			cur.Add(-1)
			return nil
		}, Options{MaxConcurrency: 3})
		for u := int64(1); u <= 20; u++ {
			_ = c.Add(mention(u, 1, 1, "a", "x"), nil)
		}
		c.Drain()
		if peak.Load() != 3 {
			t.Fatalf("peak concurrency = %d, want 3", peak.Load())
		}
	})
}

// TestConcurrentBurstsRace hammers Add from many goroutines across shared
// and distinct keys (run with -race). Every notification must be counted in
// exactly one flushed group.
func TestConcurrentBurstsRace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &recorder{}
		c := New(rec.flush, Options{Window: 20 * time.Millisecond})
		const workers, perWorker, users = 16, 200, 4
		var wg sync.WaitGroup
		var done atomic.Int64
		for w := range workers {
			wg.Go(func() {
				for i := range perWorker {
					msg := int64(w*perWorker + i + 1) // globally unique
					n := mention(int64(i%users)+1, int64(w%2)+1, msg, "s", "b")
					if err := c.Add(n, func(error) { done.Add(1) }); err != nil {
						t.Error(err)
						return
					}
					if i%25 == 0 {
						time.Sleep(7 * time.Millisecond) // straddle window boundaries
					}
				}
			})
		}
		wg.Wait()
		c.Drain()

		total := 0
		for _, g := range rec.snapshot() {
			total += g.Count
		}
		if total != workers*perWorker || done.Load() != workers*perWorker {
			t.Fatalf("total=%d done=%d, want %d", total, done.Load(), workers*perWorker)
		}
	})
}

// TestRealClockFireVsDrainRace races real timers against Drain to make sure
// no window is flushed twice or lost.
func TestRealClockFireVsDrainRace(t *testing.T) {
	for range 20 {
		var flushed atomic.Int64
		c := New(func(_ context.Context, g Group) error {
			flushed.Add(int64(g.Count))
			return nil
		}, Options{Window: time.Millisecond})
		var wg sync.WaitGroup
		for u := range 8 {
			wg.Go(func() {
				for m := range 50 {
					_ = c.Add(mention(int64(u), 1, int64(m+1), "s", "b"), nil)
				}
			})
		}
		wg.Wait()
		c.Drain()
		if flushed.Load() != 8*50 {
			t.Fatalf("flushed %d notifications, want %d", flushed.Load(), 8*50)
		}
	}
}

func TestPayload(t *testing.T) {
	long := strings.Repeat("é", MaxBodyBytes) // 2 bytes per rune
	g := Group{
		Kind: "dm", UserID: 1, ChannelID: 9007199254740993, CommunityID: 0, Count: 8,
		LatestMessageID: 1234567890123456789, LatestBody: long,
		SenderNames: []string{"Ravi", `A "quoted", name`},
	}
	p := g.Payload()
	if p["type"] != "dm" || p["count"] != "8" || p["channel_id"] != "9007199254740993" ||
		p["community_id"] != "0" || p["latest_message_id"] != "1234567890123456789" {
		t.Fatalf("payload = %v", p)
	}
	if len(p["latest_body"]) != MaxBodyBytes || !strings.HasPrefix(long, p["latest_body"]) {
		t.Fatalf("latest_body len = %d", len(p["latest_body"]))
	}
	var names []string
	if err := json.Unmarshal([]byte(p["sender_names"]), &names); err != nil || !slices.Equal(names, g.SenderNames) {
		t.Fatalf("sender_names = %q (%v)", p["sender_names"], err)
	}
	if g.CollapseKey() != "c9007199254740993" {
		t.Fatalf("collapse key = %q", g.CollapseKey())
	}
	if (Group{}).Payload()["sender_names"] != "[]" {
		t.Fatal("empty sender_names must encode as []")
	}
}

func TestTruncateUTF8(t *testing.T) {
	if got := truncateUTF8("aé", 2); got != "a" {
		t.Fatalf("got %q", got)
	}
	if got := truncateUTF8("abc", 5); got != "abc" {
		t.Fatalf("got %q", got)
	}
}

func TestNewPanicsOnNilFlush(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("want panic")
		}
	}()
	New(nil, Options{})
}
