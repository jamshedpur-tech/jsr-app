package messages

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Slowmode enforces a per-(channel, user) cooldown between messages.
type Slowmode interface {
	// Acquire returns a release function bound to this acquisition, or nil
	// and the remaining cooldown if the slot is held.
	Acquire(ctx context.Context, channelID, userID int64, ttl time.Duration) (SlowmodeRelease, time.Duration, error)
}

// SlowmodeRelease frees a failed send's slot only while it still owns it.
type SlowmodeRelease func(context.Context) error

// SlowmodeKey returns the Valkey key for one user's cooldown in a channel:
// sm:<channel_id>:<user_id>.
func SlowmodeKey(channelID, userID int64) string {
	b := make([]byte, 0, 44)
	b = append(b, "sm:"...)
	b = strconv.AppendInt(b, channelID, 10)
	b = append(b, ':')
	b = strconv.AppendInt(b, userID, 10)
	return string(b)
}

// ValkeySlowmode stores cooldowns as SET NX EX keys shared by every core-api
// instance.
type ValkeySlowmode struct {
	client valkey.Client
}

// NewValkeySlowmode returns a Slowmode backed by client.
func NewValkeySlowmode(client valkey.Client) *ValkeySlowmode {
	if client == nil {
		panic("messages: NewValkeySlowmode requires a client")
	}
	return &ValkeySlowmode{client: client}
}

// Acquire implements Slowmode with one pipelined round trip: SET NX EX plus
// PTTL for the Retry-After value.
func (v *ValkeySlowmode) Acquire(ctx context.Context, channelID, userID int64, ttl time.Duration) (SlowmodeRelease, time.Duration, error) {
	key := SlowmodeKey(channelID, userID)
	token := rand.Text()
	res := v.client.DoMulti(ctx,
		v.client.B().Set().Key(key).Value(token).Nx().Ex(ttl).Build(),
		v.client.B().Pttl().Key(key).Build(),
	)
	if err := res[0].Error(); err != nil {
		if !valkey.IsValkeyNil(err) {
			return nil, 0, fmt.Errorf("messages: slowmode set: %w", err)
		}
		// NX refused: the cooldown is still running.
		ms, err := res[1].AsInt64()
		if err != nil {
			return nil, 0, fmt.Errorf("messages: slowmode pttl: %w", err)
		}
		return nil, max(time.Duration(ms)*time.Millisecond, 0), nil
	}
	return func(ctx context.Context) error {
		if err := releaseSlowmode.Exec(ctx, v.client, []string{key}, []string{token}).Error(); err != nil {
			return fmt.Errorf("messages: slowmode release: %w", err)
		}
		return nil
	}, 0, nil
}

// Compare and delete atomically so a late failure cannot clear a newer slot.
var releaseSlowmode = valkey.NewLuaScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
    return redis.call("DEL", KEYS[1])
end
return 0`)

// MemorySlowmode is a process-local Slowmode for development, tests and as
// the fallback when Valkey is unreachable. It is safe for concurrent use.
type MemorySlowmode struct {
	now func() time.Time

	mu        sync.Mutex
	slots     map[string]*cooldown
	lastSweep time.Time
}

type cooldown struct{ until time.Time }

// memorySweepEvery bounds how often expired entries are dropped.
const memorySweepEvery = time.Minute

// NewMemorySlowmode returns an in-memory Slowmode. now may be nil (time.Now).
func NewMemorySlowmode(now func() time.Time) *MemorySlowmode {
	if now == nil {
		now = time.Now
	}
	return &MemorySlowmode{now: now, slots: make(map[string]*cooldown)}
}

// Acquire implements Slowmode.
func (m *MemorySlowmode) Acquire(_ context.Context, channelID, userID int64, ttl time.Duration) (SlowmodeRelease, time.Duration, error) {
	key := SlowmodeKey(channelID, userID)
	m.mu.Lock()
	now := m.now()
	defer m.mu.Unlock()
	if now.Sub(m.lastSweep) >= memorySweepEvery {
		m.lastSweep = now
		for k, slot := range m.slots {
			if !now.Before(slot.until) {
				delete(m.slots, k)
			}
		}
	}
	if slot := m.slots[key]; slot != nil && now.Before(slot.until) {
		return nil, slot.until.Sub(now), nil
	}
	// The slot pointer is a unique token even if two deadlines coincide.
	slot := &cooldown{until: now.Add(ttl)}
	m.slots[key] = slot
	return func(context.Context) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.slots[key] == slot {
			delete(m.slots, key)
		}
		return nil
	}, 0, nil
}

// FallbackSlowmode uses Primary (Valkey) and switches to Fallback (memory)
// for any call where Primary errors, so a Valkey outage degrades slowmode to
// per-instance enforcement instead of failing sends.
type FallbackSlowmode struct {
	Primary  Slowmode
	FailOpen bool // Skip the cooldown on primary errors instead of using Fallback.
	Fallback Slowmode
	Logger   *slog.Logger
}

// Acquire implements Slowmode.
func (f *FallbackSlowmode) Acquire(ctx context.Context, channelID, userID int64, ttl time.Duration) (SlowmodeRelease, time.Duration, error) {
	release, retry, err := f.Primary.Acquire(ctx, channelID, userID, ttl)
	if err == nil {
		return release, retry, nil
	}
	if ctx.Err() != nil {
		return nil, 0, err
	}
	if f.FailOpen {
		f.logger().WarnContext(ctx, "slowmode unavailable", "fail_open", true, "channel_id", channelID, "error", err)
		// A non-nil release signals admission. No slot was acquired.
		return func(context.Context) error { return nil }, 0, nil
	}
	f.logger().LogAttrs(ctx, slog.LevelWarn, "slowmode: primary failed, using fallback", slog.String("error", err.Error()))
	return f.Fallback.Acquire(ctx, channelID, userID, ttl)
}

func (f *FallbackSlowmode) logger() *slog.Logger {
	if f.Logger != nil {
		return f.Logger
	}
	return slog.Default()
}
