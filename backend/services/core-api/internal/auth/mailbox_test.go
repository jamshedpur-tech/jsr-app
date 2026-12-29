package auth

import (
	"context"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
)

type otpDB struct {
	fakeTx
	locked bool
	writes int
}

func (db *otpDB) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	db.writes++
	if db.locked {
		return pgconn.NewCommandTag("INSERT 0 0"), nil
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func TestRequestOTPLimits(t *testing.T) {
	now := time.Now()
	limiter := func(burst int, interval time.Duration) httpx.RateLimiter {
		l, err := httpx.NewMemoryRateLimiter(httpx.Limit{Burst: burst, Interval: interval}, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	db := &otpDB{}
	h := Handler{DB: db, OTPRate: limiter(1, time.Minute), dailyRate: limiter(dailyOTPRequests, 24*time.Hour)}
	h.Config.AppEnv = "dev"
	request := func(email string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/auth/otp/request", strings.NewReader(`{"email":"`+email+`"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.requestOTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
		now = now.Add(time.Minute)
	}
	for range 10 {
		request("qa@example.org", 200)
	}
	request("QA@example.org", 429)
	if db.writes != 10 {
		t.Fatal("daily cap reached database")
	}
	request("other@example.org", 200)
	db.locked = true
	request("other@example.org", 429)
	if db.writes != 12 {
		t.Fatal("expected conditional upsert to detect lockout")
	}
	now = now.Add(24 * time.Hour)
	db.locked = false
	request("qa@example.org", 200)
}

func TestMailboxValkey(t *testing.T) {
	addr := os.Getenv("CORE_API_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("set CORE_API_TEST_VALKEY_ADDR to run Valkey tests")
	}
	h := Handler{}
	h.Config.ValkeyAddr = addr
	limit, err := h.mailboxLimiter()
	if err != nil {
		t.Fatal(err)
	}
	client := limit.(mailboxLimit).client
	defer client.Close()
	key := "test-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	defer client.Do(context.Background(), client.B().Del().Key("rl:otp-day:"+key).Build())
	for i := 0; i <= 10; i++ {
		d, err := limit.Allow(t.Context(), key)
		if err != nil || d.Allowed != (i < 10) || (i == 10 && (d.RetryAfter < 23*time.Hour || d.RetryAfter > 24*time.Hour)) {
			t.Fatalf("request %d: %+v %v", i+1, d, err)
		}
	}

	// Age out only the oldest request. The other nine must still count.
	if err := client.Do(t.Context(), client.B().Lset().Key("rl:otp-day:"+key).Index(0).Element("0").Build()).Error(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		d, err := limit.Allow(t.Context(), key)
		if err != nil || d.Allowed != want {
			t.Fatalf("rolling window: %+v %v, want allowed=%v", d, err, want)
		}
	}
}

type unavailableLimiter struct{}

func (unavailableLimiter) Allow(context.Context, string) (httpx.Decision, error) {
	return httpx.Decision{}, context.DeadlineExceeded
}

func TestMailboxFailOpen(t *testing.T) {
	h := Handler{OTPRate: unavailableLimiter{}, dailyRate: unavailableLimiter{}}
	if !h.checkMailboxLimits(t.Context(), "key").Allowed {
		t.Fatal("unavailable limiters blocked OTP")
	}
	daily, err := httpx.NewMemoryRateLimiter(httpx.Limit{Burst: 1, Interval: time.Hour}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	h.dailyRate = daily
	if !h.checkMailboxLimits(t.Context(), "key").Allowed || h.checkMailboxLimits(t.Context(), "key").Allowed {
		t.Fatal("daily limit should resume even if minute limiter is down")
	}
}
