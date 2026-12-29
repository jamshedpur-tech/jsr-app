package auth

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/valkey-io/valkey-go"
)

const dailyOTPRequests = 10

type mailboxLimit struct{ client valkey.Client }

// Keep the last ten admission times in order. Only the oldest can block
// the next request. Valkey's clock and atomic execution are shared by all replicas.
const mailboxScript = `
local key = KEYS[1]
local limit = tonumber(ARGV[1])
local window = 86400000
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
local oldest = redis.call('LINDEX', key, -limit)
if oldest and oldest + window > now then
  return oldest + window - now
end
redis.call('RPUSH', key, now)
redis.call('LTRIM', key, -limit, -1)
redis.call('PEXPIRE', key, window)
return 0
`

func (m mailboxLimit) Allow(ctx context.Context, key string) (httpx.Decision, error) {
	cmd := m.client.B().Eval().Script(mailboxScript).Numkeys(1).Key("rl:otp-day:" + key).Arg(strconv.Itoa(dailyOTPRequests)).Build()
	ms, err := m.client.Do(ctx, cmd).AsInt64()
	return httpx.Decision{Allowed: ms == 0, RetryAfter: time.Duration(ms) * time.Millisecond}, err
}

func (h *Handler) checkMailboxLimits(ctx context.Context, key string) httpx.Decision {
	for _, limiter := range []httpx.RateLimiter{h.OTPRate, h.DailyRate} {
		d, err := limiter.Allow(ctx, key)
		if err != nil {
			return httpx.Decision{}
		}
		if !d.Allowed {
			return d
		}
	}
	return httpx.Decision{Allowed: true}
}

// NewOTPBucket uses the same burst and refill on either side of a Valkey outage.
func NewOTPBucket(client valkey.Client, logger *slog.Logger, prefix string, limit httpx.Limit) (httpx.RateLimiter, error) {
	primary, err := httpx.NewValkeyRateLimiter(client, prefix, limit)
	if err != nil {
		return nil, err
	}
	local, err := httpx.NewMemoryRateLimiter(limit, nil)
	if err != nil {
		return nil, err
	}
	return otpLimiter{primary, local, logger, prefix}, nil
}

// NewDailyOTPQuota caps each mailbox at ten admissions per rolling day.
func NewDailyOTPQuota(client valkey.Client, logger *slog.Logger) httpx.RateLimiter {
	return otpLimiter{mailboxLimit{client}, &localQuota{now: time.Now, entries: make(map[string][]time.Time)}, logger, "rl:otp-day:"}
}

type otpLimiter struct {
	primary, local httpx.RateLimiter
	logger         *slog.Logger
	name           string
}

func (l otpLimiter) Allow(ctx context.Context, key string) (httpx.Decision, error) {
	d, err := l.primary.Allow(ctx, key)
	if err != nil {
		l.logger.WarnContext(ctx, "OTP limiter unavailable", "limiter", l.name, "fallback", "memory", "request_id", httpx.RequestIDFrom(ctx), "error", err)
	} else if !d.Allowed {
		return d, nil
	}
	// Track admissions even while healthy so switching stores cannot reset
	// this instance's quota on outage or recovery.
	return l.local.Allow(ctx, key)
}

// Mirror the rolling Valkey window. A refilling bucket could allow an
// eleventh email before the first admission expires.
type localQuota struct {
	mu        sync.Mutex
	now       func() time.Time
	entries   map[string][]time.Time
	lastSweep time.Time
}

func (q *localQuota) Allow(_ context.Context, key string) (httpx.Decision, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	cutoff := now.Add(-24 * time.Hour)
	if now.Sub(q.lastSweep) >= time.Hour {
		q.lastSweep = now
		for k, times := range q.entries {
			if !times[len(times)-1].After(cutoff) {
				delete(q.entries, k)
			}
		}
	}
	times := q.entries[key]
	if len(times) == dailyOTPRequests {
		if times[0].After(cutoff) {
			return httpx.Decision{RetryAfter: times[0].Sub(cutoff)}, nil
		}
		times = times[1:]
	}
	q.entries[key] = append(times, now)
	return httpx.Decision{Allowed: true}, nil
}
