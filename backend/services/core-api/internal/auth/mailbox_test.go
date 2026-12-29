package auth

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/valkey-io/valkey-go"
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
	h := Handler{DB: db, OTPRate: limiter(1, time.Minute), DailyRate: limiter(dailyOTPRequests, 24*time.Hour)}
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
	client, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}, DisableCache: true})
	if err != nil {
		t.Fatal(err)
	}
	limit := mailboxLimit{client}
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

func TestOTPValkeyDisconnect(t *testing.T) {
	addr := os.Getenv("CORE_API_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("set CORE_API_TEST_VALKEY_ADDR to run Valkey tests")
	}
	client, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}})
	if err != nil {
		t.Fatal(err)
	}
	prefix := "test-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	bucket, err := NewOTPBucket(client, slog.Default(), prefix, httpx.Limit{Burst: 1, Interval: time.Minute})
	if err != nil {
		client.Close()
		t.Fatal(err)
	}
	daily := NewDailyOTPQuota(client, slog.Default())
	first, err := bucket.Allow(t.Context(), "mailbox")
	client.Close()
	if err != nil || !first.Allowed {
		t.Fatalf("initial request: %+v, %v", first, err)
	}
	if d, err := bucket.Allow(t.Context(), "mailbox"); err != nil || d.Allowed || d.RetryAfter <= 0 {
		t.Fatalf("minute limit after disconnect: %+v, %v", d, err)
	}
	for i := 0; i <= dailyOTPRequests; i++ {
		if d, err := daily.Allow(t.Context(), "mailbox"); err != nil || d.Allowed != (i < dailyOTPRequests) {
			t.Fatalf("daily request %d after disconnect: %+v, %v", i+1, d, err)
		}
	}
}

type unavailableLimiter struct{}

func (unavailableLimiter) Allow(context.Context, string) (httpx.Decision, error) {
	return httpx.Decision{}, context.DeadlineExceeded
}

func TestOTPBucketOutage(t *testing.T) {
	for _, limit := range []httpx.Limit{{Burst: 5, Interval: 30 * time.Second}, {Burst: 1, Interval: time.Minute}} {
		now := time.Now()
		local, err := httpx.NewMemoryRateLimiter(limit, func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		l := otpLimiter{unavailableLimiter{}, local, slog.Default(), "test"}
		check := func(key string, wait time.Duration) {
			t.Helper()
			d, err := l.Allow(t.Context(), key)
			if err != nil || d.Allowed != (wait == 0) || d.RetryAfter != wait {
				t.Fatalf("limit %+v: got %+v, %v, want wait %v", limit, d, err, wait)
			}
		}
		for range limit.Burst {
			check("a", 0)
		}
		check("a", limit.Interval)
		check("b", 0)
		now = now.Add(limit.Interval)
		check("a", 0)
	}
}

func TestDailyOTPQuotaAcrossOutage(t *testing.T) {
	now := time.Now()
	healthy, err := httpx.NewMemoryRateLimiter(httpx.Limit{Burst: 50, Interval: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	l := otpLimiter{healthy, &localQuota{now: func() time.Time { return now }, entries: make(map[string][]time.Time)}, slog.Default(), "day"}
	check := func(key string, wait time.Duration) {
		t.Helper()
		d, err := l.Allow(t.Context(), key)
		if err != nil || d.Allowed != (wait == 0) || d.RetryAfter != wait {
			t.Fatalf("got %+v, %v, want wait %v", d, err, wait)
		}
	}
	check("a", 0)
	l.primary = unavailableLimiter{}
	now = now.Add(time.Hour)
	for range dailyOTPRequests - 1 {
		check("a", 0)
	}
	check("a", 23*time.Hour)
	check("b", 0)
	l.primary = healthy
	check("a", 23*time.Hour)
	now = now.Add(23 * time.Hour)
	check("a", 0)
	check("a", time.Hour)
}
