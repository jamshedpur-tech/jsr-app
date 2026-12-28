package messages

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Slowmode enforces a per-(channel, user) cooldown between messages.
type Slowmode interface {
	// Acquire claims the user's send slot in the channel for ttl. When the
	// slot is still held it returns ok == false and how long until it frees.
	Acquire(ctx context.Context, channelID, userID int64, ttl time.Duration) (ok bool, retryAfter time.Duration, err error)
	// Release frees the slot early, used when the send fails after Acquire.
	Release(ctx context.Context, channelID, userID int64) error
}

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
func (v *ValkeySlowmode) Acquire(ctx context.Context, channelID, userID int64, ttl time.Duration) (bool, time.Duration, error) {
	key := SlowmodeKey(channelID, userID)
	res := v.client.DoMulti(ctx,
		v.client.B().Set().Key(key).Value("1").Nx().Ex(ttl).Build(),
		v.client.B().Pttl().Key(key).Build(),
	)
	if err := res[0].Error(); err != nil {
		if !valkey.IsValkeyNil(err) {
			return false, 0, fmt.Errorf("messages: slowmode set: %w", err)
		}
		// NX refused: the cooldown is still running.
		ms, err := res[1].AsInt64()
		if err != nil {
			return false, 0, fmt.Errorf("messages: slowmode pttl: %w", err)
		}
		return false, max(time.Duration(ms)*time.Millisecond, 0), nil
	}
	return true, 0, nil
}

// Release implements Slowmode.
func (v *ValkeySlowmode) Release(ctx context.Context, channelID, userID int64) error {
	if err := v.client.Do(ctx, v.client.B().Del().Key(SlowmodeKey(channelID, userID)).Build()).Error(); err != nil {
		return fmt.Errorf("messages: slowmode release: %w", err)
	}
	return nil
}

// MemorySlowmode is a process-local Slowmode for development, tests and as
// the fallback when Valkey is unreachable. It is safe for concurrent use.
type MemorySlowmode struct {
	now func() time.Time

	mu        sync.Mutex
	until     map[string]time.Time
	lastSweep time.Time
}

// memorySweepEvery bounds how often expired entries are dropped.
const memorySweepEvery = time.Minute

// NewMemorySlowmode returns an in-memory Slowmode. now may be nil (time.Now).
func NewMemorySlowmode(now func() time.Time) *MemorySlowmode {
	if now == nil {
		now = time.Now
	}
	return &MemorySlowmode{now: now, until: make(map[string]time.Time)}
}

// Acquire implements Slowmode.
func (m *MemorySlowmode) Acquire(_ context.Context, channelID, userID int64, ttl time.Duration) (bool, time.Duration, error) {
	key := SlowmodeKey(channelID, userID)
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.Sub(m.lastSweep) >= memorySweepEvery {
		m.lastSweep = now
		for k, t := range m.until {
			if !now.Before(t) {
				delete(m.until, k)
			}
		}
	}
	if t, ok := m.until[key]; ok && now.Before(t) {
		return false, t.Sub(now), nil
	}
	m.until[key] = now.Add(ttl)
	return true, 0, nil
}

// Release implements Slowmode.
func (m *MemorySlowmode) Release(_ context.Context, channelID, userID int64) error {
	m.mu.Lock()
	delete(m.until, SlowmodeKey(channelID, userID))
	m.mu.Unlock()
	return nil
}

// FallbackSlowmode uses Primary (Valkey) and switches to Fallback (memory)
// for any call where Primary errors, so a Valkey outage degrades slowmode to
// per-instance enforcement instead of failing sends.
type FallbackSlowmode struct {
	Primary  Slowmode
	Fallback Slowmode
	Logger   *slog.Logger
}

// Acquire implements Slowmode.
func (f *FallbackSlowmode) Acquire(ctx context.Context, channelID, userID int64, ttl time.Duration) (bool, time.Duration, error) {
	ok, retry, err := f.Primary.Acquire(ctx, channelID, userID, ttl)
	if err == nil {
		return ok, retry, nil
	}
	if ctx.Err() != nil {
		return false, 0, err
	}
	f.logger().LogAttrs(ctx, slog.LevelWarn, "slowmode: primary failed, using fallback", slog.String("error", err.Error()))
	return f.Fallback.Acquire(ctx, channelID, userID, ttl)
}

// Release implements Slowmode. Both backends are released because the slot
// may have been taken on either.
func (f *FallbackSlowmode) Release(ctx context.Context, channelID, userID int64) error {
	return errors.Join(
		f.Primary.Release(ctx, channelID, userID),
		f.Fallback.Release(ctx, channelID, userID),
	)
}

func (f *FallbackSlowmode) logger() *slog.Logger {
	if f.Logger != nil {
		return f.Logger
	}
	return slog.Default()
}
