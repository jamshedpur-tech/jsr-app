package snowflake

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fakeClock is a manually driven clock with millisecond resolution.
type fakeClock struct{ ms atomic.Int64 }

func newFakeClock(t time.Time) *fakeClock {
	c := &fakeClock{}
	c.set(t)
	return c
}

func (c *fakeClock) now() time.Time      { return time.UnixMilli(c.ms.Load()) }
func (c *fakeClock) set(t time.Time)     { c.ms.Store(t.UnixMilli()) }
func (c *fakeClock) add(d time.Duration) { c.ms.Add(int64(d / time.Millisecond)) }

var base = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

func mustNew(t *testing.T, node uint16, opts ...Option) *Generator {
	t.Helper()
	g, err := New(node, opts...)
	if err != nil {
		t.Fatalf("New(%d): %v", node, err)
	}
	return g
}

func mustNext(t *testing.T, g *Generator) int64 {
	t.Helper()
	id, err := g.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	return id
}

func TestEpochConstant(t *testing.T) {
	want := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	if Epoch != want || Epoch != 1767225600000 {
		t.Fatalf("Epoch = %d, want %d", Epoch, want)
	}
	if TimestampBits+NodeBits+SequenceBits != 63 {
		t.Fatalf("layout uses %d bits, want 63", TimestampBits+NodeBits+SequenceBits)
	}
}

func TestNewNodeIDValidation(t *testing.T) {
	for _, node := range []uint16{0, 1, 512, MaxNodeID} {
		g, err := New(node)
		if err != nil {
			t.Fatalf("New(%d) unexpected error: %v", node, err)
		}
		if g.NodeID() != node {
			t.Fatalf("NodeID() = %d, want %d", g.NodeID(), node)
		}
	}
	for _, node := range []uint16{MaxNodeID + 1, math.MaxUint16} {
		if _, err := New(node); !errors.Is(err, ErrInvalidNodeID) {
			t.Fatalf("New(%d) err = %v, want ErrInvalidNodeID", node, err)
		}
	}
}

func TestWithNilClockKeepsDefault(t *testing.T) {
	g := mustNew(t, 1, WithClock(nil))
	id := mustNext(t, g)
	if d := time.Since(ExtractTime(id)); d < 0 || d > time.Minute {
		t.Fatalf("ID time %v not close to now", ExtractTime(id))
	}
}

func TestBitLayout(t *testing.T) {
	clk := newFakeClock(base)
	g := mustNew(t, 777, WithClock(clk.now))

	id := mustNext(t, g)
	wantMs := base.UnixMilli() - Epoch
	if got := id >> 22; got != wantMs {
		t.Fatalf("timestamp bits = %d, want %d", got, wantMs)
	}
	if got := (id >> 12) & 0x3FF; got != 777 {
		t.Fatalf("node bits = %d, want 777", got)
	}
	if got := id & 0xFFF; got != 0 {
		t.Fatalf("sequence bits = %d, want 0", got)
	}
	if id <= 0 {
		t.Fatalf("id %d must be positive", id)
	}

	id2 := mustNext(t, g)
	if id2 != id+1 || ExtractSequence(id2) != 1 {
		t.Fatalf("second id in same ms = %d (seq %d), want %d (seq 1)", id2, ExtractSequence(id2), id+1)
	}

	clk.add(time.Millisecond)
	id3 := mustNext(t, g)
	if ExtractSequence(id3) != 0 || !ExtractTime(id3).Equal(base.Add(time.Millisecond)) {
		t.Fatalf("new ms should reset sequence: seq=%d time=%v", ExtractSequence(id3), ExtractTime(id3))
	}
}

func TestExtractors(t *testing.T) {
	clk := newFakeClock(base.Add(123 * time.Millisecond))
	g := mustNew(t, MaxNodeID, WithClock(clk.now))
	var id int64
	for range 42 {
		id = mustNext(t, g)
	}
	if got, want := ExtractTime(id), base.Add(123*time.Millisecond); !got.Equal(want) || got.Location() != time.UTC {
		t.Fatalf("ExtractTime = %v, want %v UTC", got, want)
	}
	if got := ExtractNodeID(id); got != MaxNodeID {
		t.Fatalf("ExtractNodeID = %d, want %d", got, MaxNodeID)
	}
	if got := ExtractSequence(id); got != 41 {
		t.Fatalf("ExtractSequence = %d, want 41", got)
	}
	if got := ExtractTime(0); !got.Equal(time.UnixMilli(Epoch)) {
		t.Fatalf("ExtractTime(0) = %v, want epoch", got)
	}
}

func TestMinIDForTime(t *testing.T) {
	clk := newFakeClock(base)
	g := mustNew(t, 0, WithClock(clk.now))
	first := mustNext(t, g)
	if got := MinIDForTime(base); got != first {
		t.Fatalf("MinIDForTime(base) = %d, want first ID of node 0 seq 0 = %d", got, first)
	}

	gHigh := mustNew(t, MaxNodeID, WithClock(clk.now))
	var last int64
	for range MaxSequence + 1 {
		last = mustNext(t, gHigh)
	}
	if ExtractSequence(last) != MaxSequence {
		t.Fatalf("expected exhausted sequence, got %d", ExtractSequence(last))
	}
	// Largest possible ID in base's ms is below the bound of the next ms.
	if next := MinIDForTime(base.Add(time.Millisecond)); last >= next {
		t.Fatalf("max ID in ms %d >= MinIDForTime(next ms) %d", last, next)
	}
	// Sub-millisecond precision is truncated.
	if MinIDForTime(base.Add(999*time.Microsecond)) != MinIDForTime(base) {
		t.Fatal("MinIDForTime should truncate to milliseconds")
	}
	// Round trip.
	if got := ExtractTime(MinIDForTime(base)); !got.Equal(base) {
		t.Fatalf("ExtractTime(MinIDForTime(base)) = %v, want %v", got, base)
	}

	cases := []struct {
		name string
		t    time.Time
		want int64
	}{
		{"epoch", time.UnixMilli(Epoch), 0},
		{"before epoch", time.Date(2025, 12, 31, 23, 59, 59, 0, time.UTC), 0},
		{"zero time", time.Time{}, 0},
		{"last representable ms", time.UnixMilli(Epoch + MaxTimestamp), MaxTimestamp << 22},
		{"beyond range", time.UnixMilli(Epoch + MaxTimestamp + 1), math.MaxInt64},
	}
	for _, tc := range cases {
		if got := MinIDForTime(tc.t); got != tc.want {
			t.Errorf("%s: MinIDForTime = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestClockOutOfRange(t *testing.T) {
	for name, at := range map[string]time.Time{
		"before epoch": time.UnixMilli(Epoch - 1),
		"beyond range": time.UnixMilli(Epoch + MaxTimestamp + 1),
	} {
		clk := newFakeClock(at)
		g := mustNew(t, 1, WithClock(clk.now))
		if _, err := g.Next(); !errors.Is(err, ErrTimeOutOfRange) {
			t.Errorf("%s: err = %v, want ErrTimeOutOfRange", name, err)
		}
	}
	// The last representable millisecond still works.
	clk := newFakeClock(time.UnixMilli(Epoch + MaxTimestamp))
	g := mustNew(t, MaxNodeID, WithClock(clk.now))
	id := mustNext(t, g)
	if id <= 0 || id>>22 != MaxTimestamp {
		t.Fatalf("id at max timestamp = %d", id)
	}
}

func TestDistinctNodesNeverCollide(t *testing.T) {
	clk := newFakeClock(base)
	a := mustNew(t, 1, WithClock(clk.now))
	b := mustNew(t, 2, WithClock(clk.now))
	seen := make(map[int64]struct{})
	for range 1000 {
		for _, g := range []*Generator{a, b} {
			id := mustNext(t, g)
			if _, dup := seen[id]; dup {
				t.Fatalf("duplicate id %d across nodes", id)
			}
			seen[id] = struct{}{}
		}
	}
}

// TestConcurrentUniqueAndMonotonic generates 100,000 IDs from 16 goroutines on
// one generator with the real clock.
func TestConcurrentUniqueAndMonotonic(t *testing.T) {
	const (
		total      = 100_000
		goroutines = 16
	)
	g := mustNew(t, 42)
	results := make([][]int64, goroutines)
	errs := make(chan error, goroutines)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for w := range goroutines {
		n := total / goroutines
		if w < total%goroutines {
			n++
		}
		wg.Go(func() {
			<-start
			ids := make([]int64, 0, n)
			for range n {
				id, err := g.Next()
				if err != nil {
					errs <- err
					return
				}
				ids = append(ids, id)
			}
			results[w] = ids
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Next: %v", err)
	}

	seen := make(map[int64]struct{}, total)
	for w, ids := range results {
		for i, id := range ids {
			if i > 0 && id <= ids[i-1] {
				t.Fatalf("goroutine %d: id[%d]=%d not greater than id[%d]=%d", w, i, id, i-1, ids[i-1])
			}
			if ExtractNodeID(id) != 42 {
				t.Fatalf("goroutine %d: id %d has node %d, want 42", w, id, ExtractNodeID(id))
			}
			if _, dup := seen[id]; dup {
				t.Fatalf("duplicate id %d", id)
			}
			seen[id] = struct{}{}
		}
	}
	if len(seen) != total {
		t.Fatalf("got %d unique IDs, want %d", len(seen), total)
	}
}

// TestClockRegressionWithinTolerance steps the injected clock backwards by up
// to MaxClockSkew and checks IDs keep increasing on the last issued timestamp.
func TestClockRegressionWithinTolerance(t *testing.T) {
	clk := newFakeClock(base)
	g := mustNew(t, 9, WithClock(clk.now))

	prev := mustNext(t, g)
	for _, back := range []time.Duration{1, 3, 5} {
		clk.set(base.Add(-back * time.Millisecond))
		id := mustNext(t, g)
		if id <= prev {
			t.Fatalf("after %dms regression: id %d <= previous %d", back, id, prev)
		}
		if !ExtractTime(id).Equal(base) {
			t.Fatalf("after %dms regression: id time %v, want held at %v", back, ExtractTime(id), base)
		}
		prev = id
	}

	// Clock recovers past the held timestamp: sequence resets on the new ms.
	clk.set(base.Add(time.Millisecond))
	id := mustNext(t, g)
	if id <= prev || ExtractSequence(id) != 0 {
		t.Fatalf("after recovery: id %d (seq %d), prev %d", id, ExtractSequence(id), prev)
	}
}

func TestClockRegressionBeyondTolerance(t *testing.T) {
	clk := newFakeClock(base)
	g := mustNew(t, 9, WithClock(clk.now))
	prev := mustNext(t, g)

	clk.set(base.Add(-MaxClockSkew - time.Millisecond))
	if _, err := g.Next(); !errors.Is(err, ErrClockRegression) {
		t.Fatalf("err = %v, want ErrClockRegression", err)
	}
	clk.set(base.Add(-time.Hour))
	if _, err := g.Next(); !errors.Is(err, ErrClockRegression) {
		t.Fatalf("err = %v, want ErrClockRegression", err)
	}

	// A failed call must not change state: once the clock is back within
	// tolerance the next ID continues from prev.
	clk.set(base.Add(-2 * time.Millisecond))
	if id := mustNext(t, g); id != prev+1 {
		t.Fatalf("id after failed calls = %d, want %d", id, prev+1)
	}
}

// TestSequenceExhaustionWaitsForClock exhausts the sequence while the clock is
// regressed and checks Next blocks until the clock passes the held timestamp.
func TestSequenceExhaustionWaitsForClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := newFakeClock(base)
		g := mustNew(t, 3, WithClock(clk.now))
		prev := mustNext(t, g)
		clk.set(base.Add(-2 * time.Millisecond))
		for range MaxSequence {
			id := mustNext(t, g)
			if id <= prev {
				t.Fatalf("id %d <= prev %d", id, prev)
			}
			prev = id
		}
		if ExtractSequence(prev) != MaxSequence {
			t.Fatalf("sequence = %d, want exhausted", ExtractSequence(prev))
		}

		// Advance the clock past base after 3ms of (fake) time.
		go func() {
			time.Sleep(3 * time.Millisecond)
			clk.set(base.Add(time.Millisecond))
		}()
		started := time.Now()
		id := mustNext(t, g)
		if waited := time.Since(started); waited < 3*time.Millisecond {
			t.Fatalf("Next returned after %v, expected it to wait for the clock", waited)
		}
		if id <= prev || !ExtractTime(id).Equal(base.Add(time.Millisecond)) || ExtractSequence(id) != 0 {
			t.Fatalf("id after wait: %d time=%v seq=%d", id, ExtractTime(id), ExtractSequence(id))
		}
	})
}

func TestSequenceExhaustionStalledClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := newFakeClock(base)
		g := mustNew(t, 3, WithClock(clk.now))
		for range MaxSequence + 1 {
			mustNext(t, g)
		}
		started := time.Now()
		_, err := g.Next()
		if !errors.Is(err, ErrClockStalled) {
			t.Fatalf("err = %v, want ErrClockStalled", err)
		}
		if waited := time.Since(started); waited < MaxClockSkew+time.Millisecond {
			t.Fatalf("gave up after %v, want >= %v", waited, MaxClockSkew+time.Millisecond)
		}
		// Generator still works once the clock moves.
		clk.add(time.Millisecond)
		if id := mustNext(t, g); ExtractSequence(id) != 0 {
			t.Fatalf("sequence after recovery = %d, want 0", ExtractSequence(id))
		}
	})
}

// TestSequenceExhaustionSuccessiveMillis covers a caller that loses every
// millisecond to peers: each time the clock advances, a peer drains the whole
// sequence for the new millisecond before the caller can claim an ID. The clock
// keeps moving, so the caller must keep waiting instead of reporting
// ErrClockStalled once the total wait exceeds the per-millisecond budget.
func TestSequenceExhaustionSuccessiveMillis(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const contendedFor = 4 * (MaxClockSkew + time.Millisecond)
		start := time.Now() // synctest fake time, advanced by Next's sleeps
		var g *Generator
		clock := func() time.Time {
			now := base.Add(time.Since(start))
			if time.Since(start) < contendedFor {
				// Simulate a peer that claimed every ID in the current ms.
				ms := uint64(now.UnixMilli() - Epoch)
				if old := g.state.Load(); old>>SequenceBits < ms {
					g.state.Store(ms<<SequenceBits | MaxSequence)
				}
			}
			return now
		}
		g = mustNew(t, 7, WithClock(clock))
		g.state.Store(uint64(base.UnixMilli()-Epoch)<<SequenceBits | MaxSequence)

		id, err := g.Next()
		if err != nil {
			t.Fatalf("Next with an advancing clock: %v", err)
		}
		if waited := time.Since(start); waited < contendedFor {
			t.Fatalf("Next returned after %v, expected it to wait out %v of contention", waited, contendedFor)
		}
		if got := ExtractTime(id); got.Before(base.Add(contendedFor)) || ExtractSequence(id) != 0 {
			t.Fatalf("id time=%v seq=%d, want first ID of a ms at or after %v",
				got, ExtractSequence(id), base.Add(contendedFor))
		}
	})
}

// TestConcurrentClockJitter runs many goroutines while another goroutine moves
// the injected clock forward with backwards jitter inside the tolerance. It
// runs in a synctest bubble so waits on exhausted milliseconds use fake time
// and the test does not depend on scheduler latency.
func TestConcurrentClockJitter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clk := newFakeClock(base)
		g := mustNew(t, 5, WithClock(clk.now))

		stop := make(chan struct{})
		var jitter sync.WaitGroup
		jitter.Go(func() {
			// Step i sets the clock to base + i ms + offset with offsets in
			// [-2, +2] ms, so the clock steps back by at most 3 ms relative to
			// the highest timestamp issued so far.
			offsets := []time.Duration{0, 2, -1, 1, -2, 2, 0, -1}
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				clk.set(base.Add(time.Duration(i)*time.Millisecond + offsets[i%len(offsets)]*time.Millisecond))
				time.Sleep(100 * time.Microsecond)
			}
		})

		const workers, perWorker = 8, 5_000
		results := make([][]int64, workers)
		var wg sync.WaitGroup
		var failed atomic.Value
		for w := range workers {
			wg.Go(func() {
				ids := make([]int64, 0, perWorker)
				for range perWorker {
					id, err := g.Next()
					if err != nil {
						failed.Store(err)
						return
					}
					ids = append(ids, id)
				}
				results[w] = ids
			})
		}
		wg.Wait()
		close(stop)
		jitter.Wait()
		if err, ok := failed.Load().(error); ok {
			t.Fatalf("Next: %v", err)
		}

		seen := make(map[int64]struct{}, workers*perWorker)
		for w, ids := range results {
			for i, id := range ids {
				if i > 0 && id <= ids[i-1] {
					t.Fatalf("worker %d: non-monotonic id at %d", w, i)
				}
				if _, dup := seen[id]; dup {
					t.Fatalf("duplicate id %d", id)
				}
				seen[id] = struct{}{}
			}
		}
		if len(seen) != workers*perWorker {
			t.Fatalf("got %d unique IDs, want %d", len(seen), workers*perWorker)
		}
	})
}

func BenchmarkNext(b *testing.B) {
	g, _ := New(1)
	for b.Loop() {
		if _, err := g.Next(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNextParallel(b *testing.B) {
	g, _ := New(1)
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := g.Next(); err != nil {
				b.Error(err)
				return
			}
		}
	})
}
