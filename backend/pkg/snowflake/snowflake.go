// Package snowflake generates 63-bit, time-ordered, globally unique IDs that
// fit in a PostgreSQL BIGINT.
//
// Bit layout (most significant bit is always 0, so IDs are positive int64):
//
//	| 1 bit unused | 41 bits ms since Epoch | 10 bits node ID | 12 bits sequence |
//
// A Generator is lock-free: the last issued (timestamp, sequence) pair lives in
// a single atomic.Uint64 that is advanced with a compare-and-swap loop.
//
// Clock regression guard: if the wall clock steps backwards by at most
// MaxClockSkew, the generator keeps issuing IDs on the last issued timestamp by
// advancing the sequence. If that sequence is exhausted, it waits (bounded) for
// the clock to move past the last issued timestamp. A larger regression returns
// ErrClockRegression. The generator never issues a duplicate and never issues
// an ID lower than one it issued before.
package snowflake

import (
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"time"
)

const (
	// Epoch is 2026-01-01T00:00:00Z in Unix milliseconds.
	Epoch int64 = 1767225600000

	// TimestampBits is the width of the millisecond timestamp field.
	TimestampBits = 41
	// NodeBits is the width of the node ID field.
	NodeBits = 10
	// SequenceBits is the width of the per-millisecond sequence field.
	SequenceBits = 12

	// MaxTimestamp is the largest representable ms offset from Epoch (~69.7 years).
	MaxTimestamp int64 = 1<<TimestampBits - 1
	// MaxNodeID is the largest valid node ID (1023).
	MaxNodeID = 1<<NodeBits - 1
	// MaxSequence is the largest per-millisecond sequence number (4095).
	MaxSequence = 1<<SequenceBits - 1

	nodeShift      = SequenceBits
	timestampShift = NodeBits + SequenceBits

	// MaxClockSkew is the largest backwards clock step the generator absorbs.
	// It is also the extra time Next waits for the clock to pass an exhausted
	// millisecond (the wait budget is MaxClockSkew + 1ms).
	MaxClockSkew = 5 * time.Millisecond

	maxSkewMs = int64(MaxClockSkew / time.Millisecond)
	waitStep  = 50 * time.Microsecond
)

var (
	// ErrInvalidNodeID is returned by New for node IDs above MaxNodeID.
	ErrInvalidNodeID = errors.New("snowflake: node ID out of range [0, 1023]")
	// ErrClockRegression is returned when the clock is more than MaxClockSkew
	// behind the timestamp of the last issued ID.
	ErrClockRegression = errors.New("snowflake: clock moved backwards beyond tolerance")
	// ErrClockStalled is returned when the sequence for the current millisecond
	// is exhausted and the clock does not advance within the wait budget.
	ErrClockStalled = errors.New("snowflake: clock did not advance past exhausted millisecond")
	// ErrTimeOutOfRange is returned when the clock is before Epoch or beyond
	// the 41-bit timestamp range.
	ErrTimeOutOfRange = errors.New("snowflake: clock outside the representable range")
)

// Generator issues unique IDs for one node. It is safe for concurrent use.
// The zero value is not usable; construct it with New.
type Generator struct {
	// state holds the last issued (ms since Epoch << SequenceBits | sequence).
	state atomic.Uint64
	node  uint64
	clock func() time.Time
}

// Option configures a Generator.
type Option func(*Generator)

// WithClock replaces the wall clock used for timestamps. It exists for tests
// (e.g. injecting clock regressions); production code should use the default.
// A nil clock is ignored.
func WithClock(clock func() time.Time) Option {
	return func(g *Generator) {
		if clock != nil {
			g.clock = clock
		}
	}
}

// New returns a Generator for nodeID, which must be in [0, MaxNodeID].
func New(nodeID uint16, opts ...Option) (*Generator, error) {
	if nodeID > MaxNodeID {
		return nil, fmt.Errorf("%w: %d", ErrInvalidNodeID, nodeID)
	}
	g := &Generator{node: uint64(nodeID), clock: time.Now}
	for _, opt := range opts {
		opt(g)
	}
	return g, nil
}

// NodeID returns the node ID embedded in every ID from this generator.
func (g *Generator) NodeID() uint16 { return uint16(g.node) }

// Next returns a new ID strictly greater than every ID previously returned by
// this generator.
func (g *Generator) Next() (int64, error) {
	// The stall timer covers one exhausted millisecond. Peers can advance the
	// timestamp and drain the new range while this caller sleeps; that means
	// the clock is moving, so the timer restarts whenever waitMs changes.
	var (
		deadline time.Time // zero until the first wait on waitMs
		waitMs   int64     // exhausted lastMs the deadline belongs to
	)
	for {
		// Load state before reading the clock: a goroutine preempted between
		// the two reads then sees a fresh clock against older state (a lost CAS
		// and retry) instead of a stale clock against newer state (a spurious
		// regression).
		old := g.state.Load()
		nowMs := g.clock().UnixMilli() - Epoch
		if nowMs < 0 || nowMs > MaxTimestamp {
			return 0, fmt.Errorf("%w: %d ms from epoch", ErrTimeOutOfRange, nowMs)
		}

		lastMs := int64(old >> SequenceBits)
		seq := old & MaxSequence

		var next uint64
		switch {
		case nowMs > lastMs:
			next = uint64(nowMs) << SequenceBits
		case lastMs-nowMs > maxSkewMs:
			return 0, fmt.Errorf("%w: clock is %d ms behind last issued ID (tolerance %d ms)",
				ErrClockRegression, lastMs-nowMs, maxSkewMs)
		case seq < MaxSequence:
			// Same millisecond, or a tolerated backwards step: stay on lastMs.
			next = old + 1
		default:
			// Sequence for lastMs is exhausted; wait for the clock to pass it.
			// lastMs never decreases, so a different value means it advanced.
			now := time.Now()
			if deadline.IsZero() || lastMs != waitMs {
				deadline = now.Add(MaxClockSkew + time.Millisecond)
				waitMs = lastMs
			} else if now.After(deadline) {
				return 0, fmt.Errorf("%w: waited %v", ErrClockStalled, MaxClockSkew+time.Millisecond)
			}
			time.Sleep(waitStep)
			continue
		}

		if g.state.CompareAndSwap(old, next) {
			ms := next >> SequenceBits
			return int64(ms<<timestampShift | g.node<<nodeShift | next&MaxSequence), nil
		}
	}
}

// ExtractTime returns the millisecond timestamp (UTC) embedded in id.
func ExtractTime(id int64) time.Time {
	return time.UnixMilli(id>>timestampShift + Epoch).UTC()
}

// ExtractNodeID returns the node ID embedded in id.
func ExtractNodeID(id int64) uint16 {
	return uint16(id >> nodeShift & MaxNodeID)
}

// ExtractSequence returns the sequence number embedded in id.
func ExtractSequence(id int64) uint16 {
	return uint16(id & MaxSequence)
}

// MinIDForTime returns the smallest ID that can be generated at time t
// (millisecond precision). Every ID generated in t's millisecond or later is
// >= the result, and every ID generated earlier is < it, which makes it usable
// as a range bound for queries and ID-range partitions.
//
// Times before Epoch return 0. Times beyond the 41-bit range return
// math.MaxInt64.
func MinIDForTime(t time.Time) int64 {
	ms := t.UnixMilli() - Epoch
	switch {
	case ms <= 0:
		return 0
	case ms > MaxTimestamp:
		return math.MaxInt64
	default:
		return ms << timestampShift
	}
}
