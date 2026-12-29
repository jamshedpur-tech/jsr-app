package auth

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/valkey-io/valkey-go"
)

const dailyOTPRequests = 10

type mailboxLimit struct{ client valkey.Client }

// Reuse one client for the handler lifetime. Retry initialization after a
// transient failure rather than disabling the cap or caching the error.
func (h *Handler) mailboxLimiter() (httpx.RateLimiter, error) {
	h.dailyMu.Lock()
	defer h.dailyMu.Unlock()
	if h.dailyRate == nil {
		client, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{h.Config.ValkeyAddr}, DisableCache: true})
		if err != nil {
			return nil, err
		}
		h.dailyRate = mailboxLimit{client: client}
	}
	return h.dailyRate, nil
}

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

// Keep enforcing either window when the other limiter is unavailable.
func (h *Handler) checkMailboxLimits(ctx context.Context, key string) httpx.Decision {
	decision, err := h.OTPRate.Allow(ctx, key)
	if err != nil {
		slog.WarnContext(ctx, "OTP rate limiter unavailable", "window", "minute", "fail_open", true, "error", err)
	} else if !decision.Allowed {
		return decision
	}
	daily, err := h.mailboxLimiter()
	if err == nil {
		decision, err = daily.Allow(ctx, key)
	}
	if err != nil {
		slog.WarnContext(ctx, "OTP rate limiter unavailable", "window", "day", "fail_open", true, "error", err)
		return httpx.Decision{Allowed: true}
	}
	return decision
}
