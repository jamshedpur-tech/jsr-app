package httpx

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Middleware wraps an http.Handler.
type Middleware func(http.Handler) http.Handler

// Chain applies middleware so that the first one listed is the outermost.
// Recommended order for services (Health sits before Logger so frequent
// probe traffic stays out of the request log):
//
//	httpx.Chain(mux,
//		httpx.RequestID,
//		httpx.Health(checks...),
//		httpx.Logger(log),
//		httpx.Recover(log),
//		httpx.CORS(nil),
//	)
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// ---------------------------------------------------------------------------
// Response recorder

// recorder captures the status code and body size. It forwards Flush and
// Hijack (needed by gateway-ws WebSocket upgrades) and supports
// http.ResponseController through Unwrap.
type recorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (rw *recorder) WriteHeader(code int) {
	// 1xx (except 101) are informational and may precede the real status.
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		rw.ResponseWriter.WriteHeader(code)
		return
	}
	if !rw.wroteHeader {
		rw.status = code
		rw.wroteHeader = true
	}
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *recorder) Write(b []byte) (int, error) {
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusOK)
	}
	n, err := rw.ResponseWriter.Write(b)
	rw.bytes += int64(n)
	return n, err
}

func (rw *recorder) Flush() {
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(rw.ResponseWriter).Flush()
}

func (rw *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(rw.ResponseWriter).Hijack()
	if err == nil && !rw.wroteHeader {
		rw.status = http.StatusSwitchingProtocols
		rw.wroteHeader = true
	}
	return conn, brw, err
}

func (rw *recorder) Unwrap() http.ResponseWriter { return rw.ResponseWriter }

func (rw *recorder) statusCode() int {
	if !rw.wroteHeader {
		return http.StatusOK // net/http sends 200 when the handler writes nothing
	}
	return rw.status
}

// ---------------------------------------------------------------------------
// Request ID

// RequestIDHeader carries the request ID in both directions.
const RequestIDHeader = "X-Request-ID"

type ctxKey int

const requestIDKey ctxKey = iota

// RequestID propagates a well-formed incoming X-Request-ID (1-64 characters
// of [A-Za-z0-9._-]) or generates a new one, stores it in the request
// context and echoes it in the response.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(RequestIDHeader)
		if !validRequestID(id) {
			id = rand.Text()
		}
		w.Header().Set(RequestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey, id)))
	})
}

// RequestIDFrom returns the request ID stored by RequestID, or "".
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

func validRequestID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Logging and recovery

// Logger emits one structured slog record per request after it completes.
// The query string is not logged because it may carry one-time codes.
// 5xx responses log at Error level, everything else at Info. A nil logger
// uses slog.Default().
func Logger(log *slog.Logger) Middleware {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &recorder{ResponseWriter: w}
			defer func() { // deferred so requests aborted by panics are logged too
				status := rec.statusCode()
				level := slog.LevelInfo
				if status >= 500 {
					level = slog.LevelError
				}
				log.LogAttrs(r.Context(), level, "http request",
					slog.String("request_id", RequestIDFrom(r.Context())),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.Int("status", status),
					slog.Int64("bytes", rec.bytes),
					slog.Duration("duration", time.Since(start)),
					slog.String("proto", r.Proto),
				)
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// Recover turns handler panics into a logged 500 JSON error. If the
// response was already started it aborts the connection instead, so the
// client never mistakes a truncated body for success. http.ErrAbortHandler
// is passed through untouched. A nil logger uses slog.Default().
func Recover(log *slog.Logger) Middleware {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := &recorder{ResponseWriter: w}
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				if v == http.ErrAbortHandler { //nolint:errorlint // sentinel compared by identity, as net/http does
					panic(v)
				}
				log.LogAttrs(r.Context(), slog.LevelError, "panic recovered",
					slog.String("request_id", RequestIDFrom(r.Context())),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.String("panic", fmt.Sprint(v)),
					slog.String("stack", string(debug.Stack())),
				)
				if rec.wroteHeader {
					panic(http.ErrAbortHandler)
				}
				WriteError(rec, http.StatusInternalServerError, CodeInternal, "internal server error")
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// ---------------------------------------------------------------------------
// CORS

// OriginPolicy reports whether a browser Origin may call the API.
type OriginPolicy func(origin string) bool

// DefaultOriginPolicy allows https://jamshedpur.tech, any https subdomain of
// it on the default port, and http/https localhost, 127.0.0.1 and [::1] on
// any port (local web tooling). Credentials are never allowed, so tokens
// must travel in the Authorization header.
func DefaultOriginPolicy(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return u.Scheme == "http" || u.Scheme == "https"
	}
	return u.Scheme == "https" && u.Port() == "" &&
		(host == "jamshedpur.tech" || strings.HasSuffix(host, ".jamshedpur.tech"))
}

const (
	corsAllowMethods  = "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS"
	corsAllowHeaders  = "Authorization, Content-Type, Accept, " + RequestIDHeader
	corsExposeHeaders = RequestIDHeader + ", Retry-After"
	corsMaxAge        = "600"
)

// CORS answers preflight requests and adds CORS response headers for
// allowed origins. A nil policy uses DefaultOriginPolicy. Disallowed
// preflights get 403; disallowed simple requests pass through without CORS
// headers, so the browser blocks the response.
func CORS(policy OriginPolicy) Middleware {
	if policy == nil {
		policy = DefaultOriginPolicy
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Add("Vary", "Origin")
			origin := r.Header.Get("Origin")
			if origin == "" {
				next.ServeHTTP(w, r)
				return
			}
			allowed := policy(origin)

			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Add("Vary", "Access-Control-Request-Method")
				h.Add("Vary", "Access-Control-Request-Headers")
				if !allowed {
					WriteError(w, http.StatusForbidden, CodeForbidden, "origin not allowed")
					return
				}
				h.Set("Access-Control-Allow-Origin", origin)
				h.Set("Access-Control-Allow-Methods", corsAllowMethods)
				h.Set("Access-Control-Allow-Headers", corsAllowHeaders)
				h.Set("Access-Control-Max-Age", corsMaxAge)
				w.WriteHeader(http.StatusNoContent)
				return
			}

			if allowed {
				h.Set("Access-Control-Allow-Origin", origin)
				h.Set("Access-Control-Expose-Headers", corsExposeHeaders)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ---------------------------------------------------------------------------
// Health probes

// Check is a named readiness dependency check (Postgres ping, NATS status,
// Valkey ping, draining flag, ...).
type Check struct {
	Name string
	Fn   func(ctx context.Context) error
}

// ReadyTimeout bounds all readiness checks of one /readyz request.
const ReadyTimeout = 2 * time.Second

// Health serves GET/HEAD /healthz (liveness: always 200 while the process
// can serve HTTP) and /readyz (readiness: 200 only when every check passes
// within ReadyTimeout, else 503 listing failed check names). Checks run
// concurrently; /readyz responds by the deadline even if a check ignores its
// context, and an unfinished check is reported as failed. Error details are
// not exposed. Other paths go to next.
func Health(checks ...Check) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
				next.ServeHTTP(w, r)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				WriteError(w, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "method not allowed")
				return
			}
			var failed []string
			if r.URL.Path == "/readyz" {
				failed = runChecks(r.Context(), checks)
			}
			writeHealth(w, r, failed)
		})
	}
}

// runChecks runs checks concurrently and returns the names of checks that
// failed, panicked, or had not finished when ctx (bounded by ReadyTimeout)
// expired, in declaration order. It never waits past the deadline: a check
// that ignores ctx keeps running in its own goroutine and its late result is
// discarded into the buffered channel.
func runChecks(ctx context.Context, checks []Check) []string {
	if len(checks) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, ReadyTimeout)
	defer cancel()

	type result struct {
		i   int
		err error
	}
	// Buffered to len(checks) so abandoned checks never block on send.
	results := make(chan result, len(checks))
	for i, c := range checks {
		go func() {
			var err error
			defer func() {
				if v := recover(); v != nil {
					err = fmt.Errorf("panic: %v", v)
				}
				results <- result{i: i, err: err}
			}()
			err = c.Fn(ctx)
		}()
	}

	passed := make([]bool, len(checks))
	record := func(res result) { passed[res.i] = res.err == nil }
	pending := len(checks)
wait:
	for pending > 0 {
		select {
		case res := <-results:
			record(res)
			pending--
		case <-ctx.Done():
			break wait
		}
	}
	// Keep results that were already delivered when the deadline won the
	// select race; everything still outstanding counts as failed.
drain:
	for pending > 0 {
		select {
		case res := <-results:
			record(res)
			pending--
		default:
			break drain
		}
	}

	var failed []string
	for i, ok := range passed {
		if !ok {
			failed = append(failed, checks[i].Name)
		}
	}
	return failed
}

func writeHealth(w http.ResponseWriter, r *http.Request, failed []string) {
	status, body := http.StatusOK, `{"status":"ok"}`
	if len(failed) > 0 {
		quoted := make([]string, len(failed))
		for i, name := range failed {
			quoted[i] = strconv.Quote(name)
		}
		status = http.StatusServiceUnavailable
		body = `{"status":"unavailable","failed":[` + strings.Join(quoted, ",") + `]}`
	}
	body += "\n"
	h := w.Header()
	h.Set("Content-Type", jsonWithCharset)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(body))
	}
}

// ---------------------------------------------------------------------------
// Rate limiting

// Limit is a token bucket: it holds at most Burst tokens and gains one token
// every Interval. Each request spends one token.
type Limit struct {
	Burst    int
	Interval time.Duration
}

func (l Limit) validate() error {
	if l.Burst < 1 {
		return fmt.Errorf("httpx: rate limit burst must be >= 1, got %d", l.Burst)
	}
	if l.Interval < time.Microsecond {
		return fmt.Errorf("httpx: rate limit interval must be >= 1µs, got %v", l.Interval)
	}
	return nil
}

// fullRefill is how long an untouched bucket takes to become full again.
func (l Limit) fullRefill() time.Duration {
	return time.Duration(l.Burst) * l.Interval
}

// Decision is the outcome of one RateLimiter.Allow call.
type Decision struct {
	Allowed bool
	// Remaining is the number of whole tokens left after this call.
	Remaining int
	// RetryAfter is how long until a token is available; zero when allowed.
	RetryAfter time.Duration
}

// RateLimiter spends one token from the bucket identified by key.
type RateLimiter interface {
	Allow(ctx context.Context, key string) (Decision, error)
}

// MemoryRateLimiter is a process-local token bucket for unit tests and
// single-instance development. It is safe for concurrent use.
type MemoryRateLimiter struct {
	limit Limit
	now   func() time.Time

	mu        sync.Mutex
	buckets   map[string]*memBucket
	lastSweep time.Time
}

type memBucket struct {
	tokens float64
	last   time.Time
}

// NewMemoryRateLimiter returns an in-memory limiter. now may be nil (uses
// time.Now) or a fake clock in tests.
func NewMemoryRateLimiter(limit Limit, now func() time.Time) (*MemoryRateLimiter, error) {
	if err := limit.validate(); err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	return &MemoryRateLimiter{limit: limit, now: now, buckets: make(map[string]*memBucket)}, nil
}

// Allow implements RateLimiter.
func (m *MemoryRateLimiter) Allow(_ context.Context, key string) (Decision, error) {
	now := m.now()
	burst := float64(m.limit.Burst)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.sweep(now)
	b, ok := m.buckets[key]
	if !ok {
		b = &memBucket{tokens: burst, last: now}
		m.buckets[key] = b
	}
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.tokens = math.Min(burst, b.tokens+float64(elapsed)/float64(m.limit.Interval))
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return Decision{Allowed: true, Remaining: int(b.tokens)}, nil
	}
	wait := time.Duration(math.Ceil((1 - b.tokens) * float64(m.limit.Interval)))
	return Decision{Allowed: false, Remaining: 0, RetryAfter: wait}, nil
}

// sweep drops buckets idle long enough to be full again; forgetting them is
// equivalent to keeping them. Runs at most once per full-refill period.
// Caller holds m.mu.
func (m *MemoryRateLimiter) sweep(now time.Time) {
	period := m.limit.fullRefill()
	if now.Sub(m.lastSweep) < period {
		return
	}
	m.lastSweep = now
	for k, b := range m.buckets {
		if now.Sub(b.last) >= period {
			delete(m.buckets, k)
		}
	}
}

// tokenBucketLua atomically refills and spends one token. Server time
// (TIME) is used so every service instance shares one clock. Times are in
// microseconds, which stay exact in Lua doubles.
//
// KEYS[1] = bucket key
// ARGV[1] = burst, ARGV[2] = interval (µs per token), ARGV[3] = TTL (ms)
// Returns {allowed (0/1), remaining tokens, retry after (µs)}.
const tokenBucketLua = `
local burst = tonumber(ARGV[1])
local interval = tonumber(ARGV[2])
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local state = redis.call('HMGET', KEYS[1], 'tk', 'ts')
local tokens = tonumber(state[1])
local ts = tonumber(state[2])
if tokens == nil or ts == nil then
  tokens = burst
  ts = now
end
if now > ts then
  tokens = math.min(burst, tokens + (now - ts) / interval)
  ts = now
end
local allowed = 0
local retry = 0
if tokens >= 1 then
  tokens = tokens - 1
  allowed = 1
else
  retry = math.ceil((1 - tokens) * interval)
end
redis.call('HSET', KEYS[1], 'tk', tostring(tokens), 'ts', string.format('%.0f', ts))
redis.call('PEXPIRE', KEYS[1], ARGV[3])
return {allowed, math.floor(tokens), retry}
`

var tokenBucketScript = valkey.NewLuaScript(tokenBucketLua)

// ValkeyRateLimiter is a token bucket shared by all service instances,
// stored as a Valkey hash at prefix+key and updated atomically by a Lua
// script. Keys expire once the bucket would be full again.
type ValkeyRateLimiter struct {
	client valkey.Client
	prefix string
	limit  Limit
	args   []string
}

// NewValkeyRateLimiter returns a limiter storing buckets under prefix (for
// example "rl:otp:"). Avoid raw PII in keys; hash emails before use.
func NewValkeyRateLimiter(client valkey.Client, prefix string, limit Limit) (*ValkeyRateLimiter, error) {
	if client == nil {
		return nil, errors.New("httpx: nil valkey client")
	}
	if err := limit.validate(); err != nil {
		return nil, err
	}
	ttl := limit.fullRefill().Milliseconds() + 1000
	return &ValkeyRateLimiter{
		client: client,
		prefix: prefix,
		limit:  limit,
		args: []string{
			strconv.Itoa(limit.Burst),
			strconv.FormatInt(limit.Interval.Microseconds(), 10),
			strconv.FormatInt(ttl, 10),
		},
	}, nil
}

// Allow implements RateLimiter.
func (v *ValkeyRateLimiter) Allow(ctx context.Context, key string) (Decision, error) {
	vals, err := tokenBucketScript.Exec(ctx, v.client, []string{v.prefix + key}, v.args).AsIntSlice()
	if err != nil {
		return Decision{}, fmt.Errorf("httpx: valkey rate limit: %w", err)
	}
	if len(vals) != 3 {
		return Decision{}, fmt.Errorf("httpx: valkey rate limit: unexpected reply length %d", len(vals))
	}
	return Decision{
		Allowed:    vals[0] == 1,
		Remaining:  int(vals[1]),
		RetryAfter: time.Duration(vals[2]) * time.Microsecond,
	}, nil
}

// RateLimitOptions configures the RateLimit middleware.
type RateLimitOptions struct {
	// Key derives the bucket key from the request (client IP, user ID, ...).
	// Requests with an empty key are not limited. Required.
	Key func(*http.Request) string
	// FailOpen lets requests through when the limiter errors (for example
	// Valkey is down). When false such requests get 503.
	FailOpen bool
	// Logger receives limiter errors; nil uses slog.Default().
	Logger *slog.Logger
}

// RateLimit rejects requests over the limit with 429 and a Retry-After
// header (whole seconds, at least 1).
func RateLimit(l RateLimiter, opts RateLimitOptions) Middleware {
	if l == nil || opts.Key == nil {
		panic("httpx: RateLimit requires a limiter and a Key func")
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := opts.Key(r)
			if key == "" {
				next.ServeHTTP(w, r)
				return
			}
			d, err := l.Allow(r.Context(), key)
			if err != nil {
				level := slog.LevelError
				if opts.FailOpen {
					level = slog.LevelWarn
				}
				log.LogAttrs(r.Context(), level, "rate limiter error",
					slog.Bool("fail_open", opts.FailOpen),
					slog.String("request_id", RequestIDFrom(r.Context())),
					slog.String("error", err.Error()),
				)
				if opts.FailOpen {
					next.ServeHTTP(w, r)
					return
				}
				WriteError(w, http.StatusServiceUnavailable, CodeUnavailable, "rate limiter unavailable")
				return
			}
			if !d.Allowed {
				secs := max(1, int64(math.Ceil(d.RetryAfter.Seconds())))
				w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
				WriteError(w, http.StatusTooManyRequests, CodeRateLimited, "too many requests")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
