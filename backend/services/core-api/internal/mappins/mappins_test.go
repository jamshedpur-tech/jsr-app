package mappins

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
)

// Fixture users.
const (
	alice     = int64(1)
	bob       = int64(2)
	carol     = int64(3)
	dave      = int64(4)
	erin      = int64(5)
	mod       = int64(10) // platform map moderator
	shadow    = int64(20) // shadowbanned
	shadowMod = int64(21) // shadowbanned moderator: no powers
)

// Fixture channels.
const (
	chPublic     = int64(501) // community 50, public
	chPrivate    = int64(502) // community 60, private
	chNoRead     = int64(503) // community 50, alice lacks PermRead
	commPublic   = int64(50)
	commPrivate  = int64(60)
	chPublicName = "traffic-updates"
)

var (
	catEvent   = jsrv1.MapPinCategory_MAP_PIN_CATEGORY_EVENT
	catTraffic = jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TRAFFIC_ADVISORY
	catInfra   = jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TOLL_INFRA
	catUtility = jsrv1.MapPinCategory_MAP_PIN_CATEGORY_UTILITY_ALERT
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type counterIDs struct{ n atomic.Int64 }

func (c *counterIDs) Next() (int64, error) { return c.n.Add(1), nil }

// countingLimiter wraps a limiter, counting spent tokens and optionally
// failing like an unreachable Valkey.
type countingLimiter struct {
	inner httpx.RateLimiter
	calls atomic.Int64
	fail  atomic.Bool
}

func (l *countingLimiter) Allow(ctx context.Context, key string) (httpx.Decision, error) {
	l.calls.Add(1)
	if l.fail.Load() {
		return httpx.Decision{}, errBoom
	}
	return l.inner.Allow(ctx, key)
}

type env struct {
	t          *testing.T
	clock      *testClock
	store      *fakeStore
	createRate *countingLimiter
	voteRate   *countingLimiter
	wake       chan struct{}
	mux        *http.ServeMux
}

const testUserHeader = "X-Test-User"

type uidKey struct{}

// newEnv builds a handler over a fake store. Limits match production:
// create Burst 2 / 10m, vote Burst 30 / 2s.
func newEnv(t *testing.T) *env {
	t.Helper()
	clock := &testClock{t: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)}
	return newEnvWithLimits(t, clock, httpx.Limit{Burst: 2, Interval: 10 * time.Minute})
}

func newEnvWithLimits(t *testing.T, clock *testClock, create httpx.Limit) *env {
	t.Helper()
	store := newFakeStore(clock.Now)
	for _, v := range []Viewer{
		{ID: alice, Handle: "alice", DisplayName: "Alice"},
		{ID: bob, Handle: "bob", DisplayName: "Bob"},
		{ID: carol, Handle: "carol", DisplayName: "Carol"},
		{ID: dave, Handle: "dave", DisplayName: "Dave"},
		{ID: erin, Handle: "erin", DisplayName: "Erin"},
		{ID: mod, Handle: "mod", DisplayName: "Mod", PlatformRole: platformMapModerator},
		{ID: shadow, Handle: "shadow", DisplayName: "Shadow", Shadowbanned: true},
		{ID: shadowMod, Handle: "shadowmod", DisplayName: "Shadow Mod", Shadowbanned: true, PlatformRole: platformMapModerator},
	} {
		store.users[v.ID] = v
	}
	store.links[[2]int64{chPublic, alice}] = ChannelLink{ChannelID: chPublic, CommunityID: commPublic, Name: chPublicName, Public: true, RoleBits: rbac.RoleMember}
	store.links[[2]int64{chPrivate, alice}] = ChannelLink{ChannelID: chPrivate, CommunityID: commPrivate, Name: "secret", Public: false, RoleBits: rbac.RoleMember}
	store.links[[2]int64{chNoRead, alice}] = ChannelLink{ChannelID: chNoRead, CommunityID: commPublic, Name: "staff", Public: true, RoleBits: rbac.PermSend}

	cr, err := httpx.NewMemoryRateLimiter(create, clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	vr, err := httpx.NewMemoryRateLimiter(httpx.Limit{Burst: 30, Interval: 2 * time.Second}, clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, clock: clock, store: store, wake: make(chan struct{}, 1),
		createRate: &countingLimiter{inner: cr}, voteRate: &countingLimiter{inner: vr}}
	ids := &counterIDs{}
	ids.n.Store(10_000)
	h, err := New(Config{Store: store, IDs: ids, CreateRate: e.createRate, VoteRate: e.voteRate,
		OutboxWake: e.wake, Now: clock.Now, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	e.mux = testMux(h)
	return e
}

// testMux mounts h behind a fake auth middleware reading testUserHeader.
func testMux(h *Handler) *http.ServeMux {
	mux := http.NewServeMux()
	authMw := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, _ := strconv.ParseInt(r.Header.Get(testUserHeader), 10, 64)
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), uidKey{}, uid)))
		})
	}
	h.RegisterRoutes(mux, authMw, func(ctx context.Context) (int64, bool) {
		uid, ok := ctx.Value(uidKey{}).(int64)
		return uid, ok && uid != 0
	})
	return mux
}

func (e *env) do(method, path string, uid int64, body proto.Message) *httptest.ResponseRecorder {
	e.t.Helper()
	var b []byte
	if body != nil {
		var err error
		if b, err = proto.Marshal(body); err != nil {
			e.t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	if uid != 0 {
		r.Header.Set(testUserHeader, strconv.FormatInt(uid, 10))
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func decode[T proto.Message](t *testing.T, w *httptest.ResponseRecorder, msg T) T {
	t.Helper()
	if err := proto.Unmarshal(w.Body.Bytes(), msg); err != nil {
		t.Fatalf("decode %T: %v (body %q)", msg, err, w.Body.String())
	}
	return msg
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct{ Code string }
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Code
}

func pinReq(c jsrv1.MapPinCategory, title string) *jsrv1.CreateMapPinRequest {
	return &jsrv1.CreateMapPinRequest{ClientNonce: uuid.NewString(), Category: c, Title: title, Lat: 22.8, Lng: 86.2}
}

func (e *env) create(uid int64, req *jsrv1.CreateMapPinRequest, want int) *jsrv1.MapPin {
	e.t.Helper()
	w := e.do("POST", "/v1/map/pins", uid, req)
	if w.Code != want {
		e.t.Fatalf("create by %d: got %d %s, want %d", uid, w.Code, w.Body, want)
	}
	if want != http.StatusCreated && want != http.StatusOK {
		return nil
	}
	return decode(e.t, w, &jsrv1.MapPin{})
}

func (e *env) vote(uid, pinID int64, value int32, want int) *jsrv1.VoteMapPinResponse {
	e.t.Helper()
	w := e.do("POST", "/v1/map/pins/"+strconv.FormatInt(pinID, 10)+"/vote", uid, &jsrv1.VoteMapPinRequest{Value: value})
	if w.Code != want {
		e.t.Fatalf("vote by %d: got %d %s, want %d", uid, w.Code, w.Body, want)
	}
	if want != http.StatusOK {
		return nil
	}
	return decode(e.t, w, &jsrv1.VoteMapPinResponse{})
}

func (e *env) remove(uid, pinID int64) int {
	e.t.Helper()
	return e.do("DELETE", "/v1/map/pins/"+strconv.FormatInt(pinID, 10), uid, nil).Code
}

func (e *env) list(uid int64, since int64) *jsrv1.ListMapPinsResponse {
	e.t.Helper()
	w := e.do("GET", "/v1/map/pins?since="+strconv.FormatInt(since, 10), uid, nil)
	if w.Code != http.StatusOK {
		e.t.Fatalf("list: got %d %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		e.t.Fatalf("Cache-Control = %q", got)
	}
	return decode(e.t, w, &jsrv1.ListMapPinsResponse{})
}

// deltas decodes the outbox rows written so far and resets the outbox.
func (e *env) deltas() []*jsrv1.MapPinDelta {
	e.t.Helper()
	e.store.mu.Lock()
	rows := e.store.outbox
	e.store.outbox = nil
	e.store.mu.Unlock()
	out := make([]*jsrv1.MapPinDelta, len(rows))
	for i, r := range rows {
		if r.Subject != natsub.MapDelta {
			e.t.Fatalf("outbox subject %q", r.Subject)
		}
		var f jsrv1.ServerFrame
		if err := proto.Unmarshal(r.Payload, &f); err != nil {
			e.t.Fatal(err)
		}
		if f.GetMapDelta() == nil {
			e.t.Fatalf("outbox payload is not a map delta: %v", &f)
		}
		out[i] = f.GetMapDelta()
	}
	return out
}

func (e *env) stored(id int64) Pin {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	return *e.store.pins[id]
}

func ids(pins []*jsrv1.MapPin) []int64 {
	out := make([]int64, len(pins))
	for i, p := range pins {
		out[i] = p.Id
	}
	return out
}

// ---------------------------------------------------------------------------
// rules.go

func TestBoundingBox(t *testing.T) {
	for _, tc := range []struct {
		lat, lng float64
		ok       bool
	}{
		{22.8, 86.2, true},
		{22.65, 86.05, true}, // inclusive corners
		{22.92, 86.38, true},
		{22.6499996, 86.2, true}, // rounds up to 22.650000
		{22.6499994, 86.2, false},
		{22.9200004, 86.2, true},
		{22.9200006, 86.2, false},
		{22.8, 86.0499994, false},
		{22.8, 86.3800006, false},
		{0, 0, false},
		{-22.8, -86.2, false},
		{math.NaN(), 86.2, false},
		{22.8, math.Inf(1), false},
		{1e300, 86.2, false},
	} {
		req := pinReq(catTraffic, "Jam")
		req.Lat, req.Lng = tc.lat, tc.lng
		_, err := validateCreate(req)
		if (err == nil) != tc.ok {
			t.Errorf("(%v, %v): err = %v, want ok=%v", tc.lat, tc.lng, err, tc.ok)
		}
	}
	d, err := validateCreate(&jsrv1.CreateMapPinRequest{ClientNonce: uuid.NewString(), Category: catTraffic,
		Title: "x", Lat: 22.8123456789, Lng: 86.1999995})
	if err != nil || d.LatE6 != 22_812_346 || d.LngE6 != 86_200_000 {
		t.Fatalf("rounding: %+v %v", d, err)
	}
}

func TestValidateCreate(t *testing.T) {
	ok := func() *jsrv1.CreateMapPinRequest { return pinReq(catTraffic, "  Jam at Sakchi  ") }
	d, err := validateCreate(ok())
	if err != nil || d.Title != "Jam at Sakchi" {
		t.Fatalf("trim: %q %v", d.Title, err)
	}
	for name, mutate := range map[string]func(*jsrv1.CreateMapPinRequest){
		"nonce":       func(r *jsrv1.CreateMapPinRequest) { r.ClientNonce = "nope" },
		"nil nonce":   func(r *jsrv1.CreateMapPinRequest) { r.ClientNonce = uuid.Nil.String() },
		"category":    func(r *jsrv1.CreateMapPinRequest) { r.Category = 0 },
		"category 9":  func(r *jsrv1.CreateMapPinRequest) { r.Category = 9 },
		"empty title": func(r *jsrv1.CreateMapPinRequest) { r.Title = "   " },
		"long title":  func(r *jsrv1.CreateMapPinRequest) { r.Title = strings.Repeat("é", MaxTitleRunes+1) },
		"ctrl title":  func(r *jsrv1.CreateMapPinRequest) { r.Title = "a\nb" },
		"bad utf8":    func(r *jsrv1.CreateMapPinRequest) { r.Title = "\xff" },
		"long desc":   func(r *jsrv1.CreateMapPinRequest) { r.Description = strings.Repeat("x", MaxDescRunes+1) },
		"nul desc":    func(r *jsrv1.CreateMapPinRequest) { r.Description = "a\x00b" },
		"neg channel": func(r *jsrv1.CreateMapPinRequest) { r.LinkedChannelId = -1 },
		"neg ends":    func(r *jsrv1.CreateMapPinRequest) { r.EndsAtMs = -1 },
	} {
		r := ok()
		mutate(r)
		if _, err := validateCreate(r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	r := ok()
	r.Title = strings.Repeat("é", MaxTitleRunes)
	r.Description = "line one\nline two\ttab"
	if _, err := validateCreate(r); err != nil {
		t.Fatalf("max title / multi-line description rejected: %v", err)
	}
}

func TestPinTimes(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	type want struct {
		starts, expires time.Duration // offsets from now; -1 = zero time
		err             bool
	}
	const zero = time.Duration(-1)
	for _, tc := range []struct {
		name         string
		cat          jsrv1.MapPinCategory
		starts, ends int64
		want         want
	}{
		{"traffic", catTraffic, 0, 0, want{zero, 90 * time.Minute, false}},
		{"traffic ends", catTraffic, 0, ms(time.Hour), want{err: true}},
		{"traffic starts", catTraffic, ms(time.Hour), 0, want{err: true}},
		{"event", catEvent, 0, ms(3 * time.Hour), want{zero, 3 * time.Hour, false}},
		{"event starts", catEvent, ms(time.Hour), ms(3 * time.Hour), want{time.Hour, 3 * time.Hour, false}},
		{"event ongoing", catEvent, ms(-time.Hour), ms(time.Hour), want{-time.Hour, time.Hour, false}},
		{"event no end", catEvent, 0, 0, want{err: true}},
		{"event past", catEvent, 0, ms(-time.Second), want{err: true}},
		{"event now", catEvent, 0, ms(0), want{err: true}},
		{"event 7d", catEvent, 0, ms(EventMaxTTL), want{zero, EventMaxTTL, false}},
		{"event 7d skew clamp", catEvent, 0, ms(EventMaxTTL + 5*time.Minute), want{zero, EventMaxTTL, false}},
		{"event too long", catEvent, 0, ms(EventMaxTTL + 5*time.Minute + time.Millisecond), want{err: true}},
		{"event starts after end", catEvent, ms(2 * time.Hour), ms(time.Hour), want{err: true}},
		{"event starts after clamp", catEvent, ms(EventMaxTTL + time.Minute), ms(EventMaxTTL + 2*time.Minute), want{err: true}},
		{"utility default", catUtility, 0, 0, want{zero, 6 * time.Hour, false}},
		{"utility raised", catUtility, 0, ms(time.Hour), want{zero, 6 * time.Hour, false}},
		{"utility past raised", catUtility, 0, ms(-time.Hour), want{zero, 6 * time.Hour, false}},
		{"utility 12h", catUtility, 0, ms(12 * time.Hour), want{zero, 12 * time.Hour, false}},
		{"utility skew clamp", catUtility, 0, ms(24*time.Hour + 4*time.Minute), want{zero, 24 * time.Hour, false}},
		{"utility too long", catUtility, 0, ms(24*time.Hour + 6*time.Minute), want{err: true}},
		{"utility starts", catUtility, ms(time.Hour), 0, want{err: true}},
		{"infra", catInfra, 0, 0, want{zero, zero, false}},
		{"infra ends", catInfra, 0, ms(time.Hour), want{err: true}},
	} {
		starts, expires, err := pinTimes(tc.cat, now, tc.starts, tc.ends)
		if tc.want.err {
			if err == nil {
				t.Errorf("%s: accepted (expires %v)", tc.name, expires)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		at := func(d time.Duration) time.Time {
			if d == zero {
				return time.Time{}
			}
			return now.Add(d)
		}
		if !starts.Equal(at(tc.want.starts)) || !expires.Equal(at(tc.want.expires)) {
			t.Errorf("%s: starts %v expires %v", tc.name, starts, expires)
		}
	}
}

func TestVoteMath(t *testing.T) {
	for _, tc := range []struct {
		prev        int32
		prevCounted bool
		value       int32
		counted     bool
		dC, dX      int32
	}{
		{0, false, 1, true, 1, 0},
		{0, false, -1, true, 0, 1},
		{1, true, -1, true, -1, 1}, // flip +1 -> -1
		{-1, true, 1, true, 1, -1}, // flip -1 -> +1
		{1, false, -1, true, 0, 1}, // old vote was uncounted
		{0, false, 1, false, 0, 0}, // shadowbanned
		{1, true, -1, false, -1, 0},
	} {
		dC, dX := voteDeltas(tc.prev, tc.prevCounted, tc.value, tc.counted)
		if dC != tc.dC || dX != tc.dX {
			t.Errorf("%+v: got %d,%d", tc, dC, dX)
		}
	}
	if !extendsTTL(false, 1, true) || extendsTTL(true, 1, true) || extendsTTL(false, -1, true) || extendsTTL(false, 1, false) {
		t.Fatal("extendsTTL: only a first counted +1 extends")
	}

	created := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	traffic := voteState{Category: catTraffic, ExpiresAt: created.Add(TrafficTTL), CreatedAt: created}
	if o := applyVote(traffic, 1, 0, true); !o.ExpiresAt.Equal(created.Add(2*time.Hour)) || o.ConfirmCount != 1 {
		t.Fatalf("extend: %+v", o)
	}
	nearCap := traffic
	nearCap.ExpiresAt = created.Add(5*time.Hour + 50*time.Minute)
	if o := applyVote(nearCap, 1, 0, true); !o.ExpiresAt.Equal(created.Add(VoteExtensionCap)) {
		t.Fatalf("cap: %v", o.ExpiresAt)
	}
	// A 24h utility alert is past the cap: GREATEST keeps it, never shortens.
	long := voteState{Category: catUtility, ExpiresAt: created.Add(24 * time.Hour), CreatedAt: created}
	if o := applyVote(long, 1, 0, true); !o.ExpiresAt.Equal(long.ExpiresAt) {
		t.Fatalf("shortened: %v", o.ExpiresAt)
	}
	event := voteState{Category: catEvent, ExpiresAt: created.Add(time.Hour), CreatedAt: created}
	if o := applyVote(event, 1, 0, true); !o.ExpiresAt.Equal(event.ExpiresAt) {
		t.Fatalf("event extended: %v", o.ExpiresAt)
	}
	if o := applyVote(traffic, 1, 0, false); !o.ExpiresAt.Equal(traffic.ExpiresAt) {
		t.Fatal("extended without extend flag")
	}

	clear2 := traffic
	clear2.ClearCount = 2
	if o := applyVote(clear2, 0, 1, false); !o.Cleared {
		t.Fatal("3 clears vs 0 confirms must clear")
	}
	tied := clear2
	tied.ConfirmCount = 3
	if o := applyVote(tied, 0, 1, false); o.Cleared {
		t.Fatal("3 clears vs 3 confirms must not clear")
	}
	if o := applyVote(clear2, 0, 0, false); o.Cleared {
		t.Fatal("2 clears must not clear")
	}
	infra := voteState{Category: catInfra, ClearCount: 100, CreatedAt: created}
	if o := applyVote(infra, 0, 1, true); o.Cleared || !o.ExpiresAt.IsZero() {
		t.Fatalf("permanent pin cleared or given an expiry: %+v", o)
	}
	if o := applyVote(voteState{Category: catTraffic, ExpiresAt: created}, -1, -1, false); o.ConfirmCount != 0 || o.ClearCount != 0 {
		t.Fatalf("counters went negative: %+v", o)
	}
}

// ---------------------------------------------------------------------------
// POST /v1/map/pins

func TestCreatePin(t *testing.T) {
	e := newEnv(t)
	req := pinReq(catTraffic, "Jam near Sakchi")
	req.Description = "Two lanes blocked"
	got := e.create(alice, req, http.StatusCreated)
	now := e.clock.Now()
	if got.AuthorId != alice || got.AuthorHandle != "alice" || got.Title != "Jam near Sakchi" ||
		got.Lat != 22.8 || got.Lng != 86.2 || got.Permanent || got.Version != 1 ||
		got.ExpiresAtMs != now.Add(TrafficTTL).UnixMilli() || got.CreatedAtMs != now.UnixMilli() {
		t.Fatalf("pin = %v", got)
	}
	select {
	case <-e.wake:
	default:
		t.Fatal("relay not woken")
	}
	d := e.deltas()
	if len(d) != 1 || len(d[0].Upserted) != 1 || d[0].Upserted[0].Id != got.Id || d[0].Upserted[0].MyVote != 0 {
		t.Fatalf("deltas = %v", d)
	}

	if w := e.do("POST", "/v1/map/pins", 0, req); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", w.Code)
	}
	bad := pinReq(catTraffic, "x")
	bad.Lat = 23.5
	if w := e.do("POST", "/v1/map/pins", alice, bad); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "inside Jamshedpur") {
		t.Fatalf("outside bbox: %d %s", w.Code, w.Body)
	}
	ev := pinReq(catEvent, "Concert")
	ev.EndsAtMs = now.Add(8 * 24 * time.Hour).UnixMilli()
	e.create(bob, ev, http.StatusBadRequest)
	if e.createRate.calls.Load() != 1 {
		t.Fatalf("invalid requests spent rate tokens: %d", e.createRate.calls.Load())
	}
}

func TestCreateNonceReplayDoesNotSpendRateToken(t *testing.T) {
	e := newEnv(t)
	req := pinReq(catTraffic, "Jam")
	first := e.create(alice, req, http.StatusCreated)
	e.deltas()
	for range 5 {
		again := e.create(alice, req, http.StatusOK)
		if again.Id != first.Id {
			t.Fatalf("replay returned pin %d, want %d", again.Id, first.Id)
		}
	}
	if n := e.createRate.calls.Load(); n != 1 {
		t.Fatalf("replays spent rate tokens: %d calls", n)
	}
	if d := e.deltas(); len(d) != 0 {
		t.Fatalf("replay wrote outbox rows: %v", d)
	}
	// The second token is still there.
	e.create(alice, pinReq(catTraffic, "Second"), http.StatusCreated)
	// Same nonce from another user is a different pin.
	if p := e.create(bob, req, http.StatusCreated); p.Id == first.Id {
		t.Fatal("nonce leaked across authors")
	}
}

func TestCreateRateLimit(t *testing.T) {
	e := newEnv(t)
	e.create(alice, pinReq(catTraffic, "1"), http.StatusCreated)
	e.create(alice, pinReq(catTraffic, "2"), http.StatusCreated)
	w := e.do("POST", "/v1/map/pins", alice, pinReq(catTraffic, "3"))
	if w.Code != http.StatusTooManyRequests || errCode(t, w) != httpx.CodeRateLimited || w.Header().Get("Retry-After") == "" {
		t.Fatalf("third create: %d %s %v", w.Code, w.Body, w.Header())
	}
	// Other users have their own bucket.
	e.create(bob, pinReq(catTraffic, "b"), http.StatusCreated)

	e.createRate.fail.Store(true)
	if w := e.do("POST", "/v1/map/pins", carol, pinReq(catTraffic, "c")); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("valkey down: %d (must fail closed)", w.Code)
	}
	// Moderator infrastructure pins are exempt from the limiter, even when
	// it is down.
	e.create(mod, pinReq(catInfra, "New toll plaza"), http.StatusCreated)
}

func TestMaxActivePinsAcrossRateWindows(t *testing.T) {
	e := newEnv(t)
	// Space creates out so the 2-per-10-minutes bucket always has a token:
	// only the active-pin cap can stop the fourth pin.
	for i := range MaxActivePins {
		e.create(alice, pinReq(catTraffic, "pin "+strconv.Itoa(i)), http.StatusCreated)
		e.clock.Advance(10 * time.Minute)
	}
	w := e.do("POST", "/v1/map/pins", alice, pinReq(catTraffic, "bomb"))
	if w.Code != http.StatusTooManyRequests || errCode(t, w) != CodeActivePinLimit {
		t.Fatalf("fourth active pin: %d %s", w.Code, w.Body)
	}
	// Shadowbanned users hit the same cap.
	for i := range MaxActivePins {
		e.create(shadow, pinReq(catUtility, "s"+strconv.Itoa(i)), http.StatusCreated)
		e.clock.Advance(10 * time.Minute)
	}
	e.create(shadow, pinReq(catUtility, "s4"), http.StatusTooManyRequests)

	// Once the first traffic pin expires (90 min after creation) a slot frees.
	e.clock.Advance(TrafficTTL)
	e.create(alice, pinReq(catTraffic, "after expiry"), http.StatusCreated)
	// Removing a pin frees a slot too.
	e.clock.Advance(10 * time.Minute)
	list := e.list(alice, 0)
	if e.remove(alice, list.Pins[len(list.Pins)-1].Id) != http.StatusNoContent {
		t.Fatal("remove")
	}
	e.create(alice, pinReq(catTraffic, "after remove"), http.StatusCreated)

	// Moderators are not capped.
	for i := range MaxActivePins + 2 {
		e.create(mod, pinReq(catInfra, "infra "+strconv.Itoa(i)), http.StatusCreated)
	}
}

func TestTollInfraModeratorOnly(t *testing.T) {
	e := newEnv(t)
	w := e.do("POST", "/v1/map/pins", alice, pinReq(catInfra, "Fake toll"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-moderator: %d", w.Code)
	}
	e.create(shadowMod, pinReq(catInfra, "Fake toll"), http.StatusForbidden)
	if e.createRate.calls.Load() != 0 {
		t.Fatal("forbidden create spent a token")
	}
	p := e.create(mod, pinReq(catInfra, "Kadma toll"), http.StatusCreated)
	if !p.Permanent || p.ExpiresAtMs != 0 {
		t.Fatalf("infra pin not permanent: %v", p)
	}
	if e.createRate.calls.Load() != 0 {
		t.Fatal("moderator infra pin spent a token")
	}
	// A moderator's ordinary pins are still rate limited.
	e.create(mod, pinReq(catTraffic, "1"), http.StatusCreated)
	if e.createRate.calls.Load() != 1 {
		t.Fatal("moderator traffic pin was not rate limited")
	}
}

func TestLinkedChannel(t *testing.T) {
	e := newEnv(t)
	link := func(uid, ch int64, want int) *jsrv1.MapPin {
		req := pinReq(catEvent, "Meetup")
		req.EndsAtMs = e.clock.Now().Add(2 * time.Hour).UnixMilli()
		req.LinkedChannelId = ch
		return e.create(uid, req, want)
	}
	p := link(alice, chPublic, http.StatusCreated)
	if p.LinkedChannelId != chPublic || p.LinkedCommunityId != commPublic || p.LinkedChannelName != chPublicName {
		t.Fatalf("linked fields: %v", p)
	}
	if d := e.deltas(); d[0].Upserted[0].LinkedCommunityId != commPublic || d[0].Upserted[0].LinkedChannelName != chPublicName {
		t.Fatalf("broadcast linked fields: %v", d)
	}
	// Private community: 400 for its members; outsiders get the same 404 as
	// for a channel that does not exist.
	w := e.do("POST", "/v1/map/pins", alice, func() *jsrv1.CreateMapPinRequest {
		r := pinReq(catTraffic, "x")
		r.LinkedChannelId = chPrivate
		return r
	}())
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("private channel: %d %s", w.Code, w.Body)
	}
	notMember := e.do("POST", "/v1/map/pins", bob, func() *jsrv1.CreateMapPinRequest {
		r := pinReq(catTraffic, "x")
		r.LinkedChannelId = chPrivate
		return r
	}())
	missing := e.do("POST", "/v1/map/pins", bob, func() *jsrv1.CreateMapPinRequest {
		r := pinReq(catTraffic, "x")
		r.LinkedChannelId = 99999
		return r
	}())
	if notMember.Code != http.StatusNotFound || missing.Code != http.StatusNotFound || notMember.Body.String() != missing.Body.String() {
		t.Fatalf("probe: %d %s vs %d %s", notMember.Code, notMember.Body, missing.Code, missing.Body)
	}
	link(alice, chNoRead, http.StatusForbidden)
	if n := e.createRate.calls.Load(); n != 1 {
		t.Fatalf("rejected links spent tokens: %d", n)
	}
}

// Regression (PR #51 review): authorization that changes between the
// handler's pre-checks and the store transaction is enforced by the store, so
// a stale check can never publish a private channel or a shadowbanned pin.
func TestCreateRechecksAuthorizationInTransaction(t *testing.T) {
	linked := func(e *env) *jsrv1.CreateMapPinRequest {
		req := pinReq(catEvent, "Meetup")
		req.EndsAtMs = e.clock.Now().Add(2 * time.Hour).UnixMilli()
		req.LinkedChannelId = chPublic
		return req
	}
	for _, tc := range []struct {
		name   string
		uid    int64
		req    func(e *env) *jsrv1.CreateMapPinRequest
		change func(s *fakeStore)
		want   int
	}{
		{"community turns private", alice, linked, func(s *fakeStore) {
			l := s.links[[2]int64{chPublic, alice}]
			l.Public = false
			s.links[[2]int64{chPublic, alice}] = l
		}, http.StatusBadRequest},
		{"read permission revoked", alice, linked, func(s *fakeStore) {
			l := s.links[[2]int64{chPublic, alice}]
			l.RoleBits = rbac.PermSend
			s.links[[2]int64{chPublic, alice}] = l
		}, http.StatusForbidden},
		{"author kicked", alice, linked, func(s *fakeStore) {
			delete(s.links, [2]int64{chPublic, alice})
		}, http.StatusNotFound},
		{"moderator demoted", mod, func(*env) *jsrv1.CreateMapPinRequest { return pinReq(catInfra, "Bridge") }, func(s *fakeStore) {
			v := s.users[mod]
			v.PlatformRole = 0
			s.users[mod] = v
		}, http.StatusForbidden},
		{"moderator shadowbanned", mod, func(*env) *jsrv1.CreateMapPinRequest { return pinReq(catInfra, "Bridge") }, func(s *fakeStore) {
			v := s.users[mod]
			v.Shadowbanned = true
			s.users[mod] = v
		}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.store.beforeCreate = tc.change
			w := e.do("POST", "/v1/map/pins", tc.uid, tc.req(e))
			if w.Code != tc.want || strings.Contains(w.Body.String(), chPublicName) {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, tc.want)
			}
			if len(e.store.pins) != 0 || len(e.deltas()) != 0 {
				t.Fatalf("rejected create stored %d pins or wrote outbox rows", len(e.store.pins))
			}
		})
	}

	t.Run("author shadowbanned", func(t *testing.T) {
		e := newEnv(t)
		e.store.beforeCreate = func(s *fakeStore) {
			v := s.users[alice]
			v.Shadowbanned = true
			s.users[alice] = v
		}
		p := e.create(alice, linked(e), http.StatusCreated)
		if d := e.deltas(); len(d) != 0 {
			t.Fatalf("pin by a just-shadowbanned author broadcast: %v", d)
		}
		select {
		case <-e.wake:
			t.Fatal("relay woken")
		default:
		}
		if got := e.list(bob, 0).Pins; len(got) != 0 || !containsID(e.list(alice, 0).Pins, p.Id) {
			t.Fatalf("visibility: others %v", ids(got))
		}
	})

	t.Run("demoted moderator is capped", func(t *testing.T) {
		e := newEnvWithLimits(t, &testClock{t: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)},
			httpx.Limit{Burst: 100, Interval: time.Millisecond})
		for range MaxActivePins {
			e.create(mod, pinReq(catTraffic, "Jam"), http.StatusCreated)
		}
		e.store.beforeCreate = func(s *fakeStore) {
			v := s.users[mod]
			v.PlatformRole = 0
			s.users[mod] = v
		}
		if w := e.do("POST", "/v1/map/pins", mod, pinReq(catTraffic, "Jam")); w.Code != http.StatusTooManyRequests || errCode(t, w) != CodeActivePinLimit {
			t.Fatalf("demoted moderator over the cap: %d %s", w.Code, w.Body)
		}
	})
}

// ---------------------------------------------------------------------------
// Shadowban isolation

func TestShadowbannedAuthorIsolation(t *testing.T) {
	e := newEnv(t)
	p := e.create(shadow, pinReq(catTraffic, "Hidden jam"), http.StatusCreated)
	if d := e.deltas(); len(d) != 0 {
		t.Fatalf("shadowbanned create wrote outbox rows: %v", d)
	}
	select {
	case <-e.wake:
		t.Fatal("relay woken for a shadowbanned pin")
	default:
	}
	if got := ids(e.list(shadow, 0).Pins); len(got) != 1 || got[0] != p.Id {
		t.Fatalf("author does not see own pin: %v", got)
	}
	if got := e.list(bob, 0).Pins; len(got) != 0 {
		t.Fatalf("others see the shadowbanned pin: %v", got)
	}
	// Others cannot vote on or remove it, and it looks missing.
	e.vote(bob, p.Id, 1, http.StatusNotFound)
	if c := e.remove(bob, p.Id); c != http.StatusNotFound {
		t.Fatalf("remove by other: %d", c)
	}
	// The author can remove it; still nothing is broadcast.
	if c := e.remove(shadow, p.Id); c != http.StatusNoContent {
		t.Fatalf("remove by author: %d", c)
	}
	if d := e.deltas(); len(d) != 0 {
		t.Fatalf("removal broadcast: %v", d)
	}
	// Delta sync never reveals the tombstone to others.
	if rm := e.list(bob, e.clock.Now().Add(-time.Minute).UnixMilli()).Removed; len(rm) != 0 {
		t.Fatalf("tombstone leaked: %v", rm)
	}
}

func TestShadowbannedVoterIsolation(t *testing.T) {
	e := newEnv(t)
	p := e.create(alice, pinReq(catTraffic, "Jam"), http.StatusCreated)
	e.deltas()
	before := e.stored(p.Id)

	res := e.vote(shadow, p.Id, 1, http.StatusOK)
	if res.MyVote != 1 || res.Pin.MyVote != 1 || res.Pin.ConfirmCount != 1 {
		t.Fatalf("voter does not see own vote: %v", res)
	}
	// Flipping to -1 is stored for the voter only as well.
	e.vote(shadow, p.Id, -1, http.StatusOK)
	after := e.stored(p.Id)
	if after.ConfirmCount != before.ConfirmCount || after.ClearCount != before.ClearCount ||
		!after.ExpiresAt.Equal(before.ExpiresAt) || after.Version != before.Version {
		t.Fatalf("shadowbanned votes changed public state: %+v -> %+v", before, after)
	}
	if d := e.deltas(); len(d) != 0 {
		t.Fatalf("shadowbanned votes wrote outbox rows: %v", d)
	}
	if got := e.list(bob, 0).Pins[0]; got.ConfirmCount != 0 || got.ClearCount != 0 {
		t.Fatalf("public counts include shadowbanned vote: %v", got)
	}
}

// Regression (PR #51 review): a counted voter who is shadowbanned and then
// flips must not lose the stored counted flag, or lifting the ban would let
// the old contribution be counted twice.
func TestShadowbannedVoterKeepsPreBanVote(t *testing.T) {
	e := newEnv(t)
	p := e.create(alice, pinReq(catUtility, "Water cut"), http.StatusCreated)
	e.vote(bob, p.Id, 1, http.StatusOK)
	e.deltas()
	key := [2]int64{p.Id, bob}
	before := e.stored(p.Id)
	if before.ConfirmCount != 1 || e.store.votes[key] != (fakeVote{Value: 1, Counted: true}) {
		t.Fatalf("setup: %+v %+v", before, e.store.votes[key])
	}

	banned := e.store.users[bob]
	banned.Shadowbanned = true
	e.store.users[bob] = banned
	for range 2 { // repeating the flip changes nothing either
		res := e.vote(bob, p.Id, -1, http.StatusOK)
		if res.MyVote != -1 || res.Pin.MyVote != -1 || res.Pin.ConfirmCount != 0 || res.Pin.ClearCount != 1 {
			t.Fatalf("banned flip as seen by voter: %v", res)
		}
		if got := e.store.votes[key]; got != (fakeVote{Value: 1, Counted: true}) {
			t.Fatalf("banned flip rewrote the counted vote: %+v", got)
		}
		if after := e.stored(p.Id); after.ConfirmCount != 1 || after.ClearCount != 0 || after.Version != before.Version {
			t.Fatalf("banned flip changed public state: %+v", after)
		}
	}
	if res := e.vote(bob, p.Id, 1, http.StatusOK); res.Pin.ConfirmCount != 1 || res.Pin.ClearCount != 0 {
		t.Fatalf("banned re-vote of the counted value: %v", res)
	}
	if d := e.deltas(); len(d) != 0 {
		t.Fatalf("banned votes wrote outbox rows: %v", d)
	}

	// Lifting the ban: the next flip moves exactly one vote.
	banned.Shadowbanned = false
	e.store.users[bob] = banned
	res := e.vote(bob, p.Id, -1, http.StatusOK)
	if res.Pin.ConfirmCount != 0 || res.Pin.ClearCount != 1 {
		t.Fatalf("unbanned flip: %v", res)
	}
	res = e.vote(bob, p.Id, 1, http.StatusOK)
	if res.Pin.ConfirmCount != 1 || res.Pin.ClearCount != 0 {
		t.Fatalf("unbanned flip back: %v", res)
	}
}

// ---------------------------------------------------------------------------
// POST /v1/map/pins/{id}/vote

func TestVoteFlowExtendFlipAndCrowdClear(t *testing.T) {
	e := newEnv(t)
	p := e.create(alice, pinReq(catTraffic, "Jam"), http.StatusCreated)
	created := e.clock.Now()
	e.deltas()

	e.vote(alice, p.Id, 1, http.StatusForbidden) // own pin
	if w := e.do("POST", "/v1/map/pins/"+strconv.FormatInt(p.Id, 10)+"/vote", bob, &jsrv1.VoteMapPinRequest{Value: 2}); w.Code != http.StatusBadRequest {
		t.Fatalf("value 2: %d", w.Code)
	}
	if w := e.do("POST", "/v1/map/pins/"+strconv.FormatInt(p.Id, 10)+"/vote", bob, &jsrv1.VoteMapPinRequest{PinId: p.Id + 1, Value: 1}); w.Code != http.StatusBadRequest {
		t.Fatalf("pin_id mismatch: %d", w.Code)
	}
	e.vote(bob, 424242, 1, http.StatusNotFound)

	// +1 extends by 30 minutes.
	res := e.vote(bob, p.Id, 1, http.StatusOK)
	if res.Pin.ConfirmCount != 1 || res.MyVote != 1 || res.Pin.MyVote != 1 ||
		res.Pin.ExpiresAtMs != created.Add(TrafficTTL+VoteExtension).UnixMilli() || res.Pin.Version != 2 {
		t.Fatalf("+1: %v", res)
	}
	d := e.deltas()
	if len(d) != 1 || d[0].Upserted[0].ConfirmCount != 1 || d[0].Upserted[0].MyVote != 0 {
		t.Fatalf("+1 delta: %v", d)
	}
	// Repeating the same vote is a no-op: no outbox row, no extension.
	res = e.vote(bob, p.Id, 1, http.StatusOK)
	if res.Pin.Version != 2 || len(e.deltas()) != 0 {
		t.Fatalf("repeat vote changed state: %v", res)
	}
	// Flip +1 -> -1 -> +1: counts follow, and the flip back does not extend.
	res = e.vote(bob, p.Id, -1, http.StatusOK)
	if res.Pin.ConfirmCount != 0 || res.Pin.ClearCount != 1 || res.Pin.MyVote != -1 {
		t.Fatalf("flip to -1: %v", res)
	}
	res = e.vote(bob, p.Id, 1, http.StatusOK)
	if res.Pin.ConfirmCount != 1 || res.Pin.ClearCount != 0 || res.Pin.ExpiresAtMs != created.Add(TrafficTTL+VoteExtension).UnixMilli() {
		t.Fatalf("flip back: %v", res)
	}
	e.deltas()

	// Three clears against one confirm crowd-clear the pin.
	e.vote(carol, p.Id, -1, http.StatusOK)
	e.vote(dave, p.Id, -1, http.StatusOK)
	if e.stored(p.Id).Deleted() {
		t.Fatal("cleared at 2 clears")
	}
	res = e.vote(erin, p.Id, -1, http.StatusOK)
	if !res.Removed || res.Pin != nil || res.MyVote != -1 {
		t.Fatalf("crowd clear: %v", res)
	}
	d = e.deltas()
	last := d[len(d)-1]
	if len(last.Removed) != 1 || last.Removed[0].PinId != p.Id ||
		last.Removed[0].Reason != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_CROWD_CLEARED || len(last.Upserted) != 0 {
		t.Fatalf("crowd clear delta: %v", last)
	}
	e.vote(mod, p.Id, 1, http.StatusNotFound) // removed pins take no votes

	// Delta sync reports the tombstone.
	rm := e.list(bob, created.Add(-time.Second).UnixMilli()).Removed
	if len(rm) != 1 || rm[0].PinId != p.Id || rm[0].Reason != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_CROWD_CLEARED {
		t.Fatalf("tombstone: %v", rm)
	}
}

func TestVoteExtensionCap(t *testing.T) {
	e := newEnv(t)
	p := e.create(alice, pinReq(catTraffic, "Jam"), http.StatusCreated)
	created := e.clock.Now()
	voters := []int64{bob, carol, dave, erin, mod}
	for i := int64(100); i < 120; i++ {
		e.store.users[i] = Viewer{ID: i, Handle: "u" + strconv.FormatInt(i, 10), DisplayName: "U"}
		voters = append(voters, i)
	}
	var res *jsrv1.VoteMapPinResponse
	for _, v := range voters {
		res = e.vote(v, p.Id, 1, http.StatusOK)
	}
	if res.Pin.ExpiresAtMs != created.Add(VoteExtensionCap).UnixMilli() || int(res.Pin.ConfirmCount) != len(voters) {
		t.Fatalf("cap: expires %v confirms %d", time.UnixMilli(res.Pin.ExpiresAtMs).Sub(created), res.Pin.ConfirmCount)
	}
	// Expiry still applies after the cap.
	e.clock.Advance(VoteExtensionCap)
	e.vote(bob, p.Id, -1, http.StatusNotFound)
}

func TestPermanentPinsCannotBeCrowdCleared(t *testing.T) {
	e := newEnv(t)
	p := e.create(mod, pinReq(catInfra, "Kharkai Bridge"), http.StatusCreated)
	for _, v := range []int64{alice, bob, carol, dave, erin} {
		res := e.vote(v, p.Id, -1, http.StatusOK)
		if res.Removed || res.Pin.ExpiresAtMs != 0 || !res.Pin.Permanent {
			t.Fatalf("permanent pin changed: %v", res)
		}
	}
	if st := e.stored(p.Id); st.Deleted() || st.ClearCount != 5 {
		t.Fatalf("stored: %+v", st)
	}
	// +1 never gives a permanent pin an expiry.
	e.store.users[30] = Viewer{ID: 30, Handle: "zed", DisplayName: "Zed"}
	if res := e.vote(30, p.Id, 1, http.StatusOK); res.Pin.ExpiresAtMs != 0 {
		t.Fatalf("permanent pin extended: %v", res)
	}
}

func TestVoteRateLimitFailsClosed(t *testing.T) {
	e := newEnv(t)
	p := e.create(alice, pinReq(catTraffic, "Jam"), http.StatusCreated)
	for i := range 30 {
		e.vote(bob, p.Id, []int32{1, -1}[i%2], http.StatusOK)
	}
	w := e.do("POST", "/v1/map/pins/"+strconv.FormatInt(p.Id, 10)+"/vote", bob, &jsrv1.VoteMapPinRequest{Value: 1})
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "2" {
		t.Fatalf("31st vote: %d %v", w.Code, w.Header())
	}
	e.voteRate.fail.Store(true)
	e.vote(carol, p.Id, 1, http.StatusServiceUnavailable)
}

// ---------------------------------------------------------------------------
// DELETE /v1/map/pins/{id}

func TestRemovePin(t *testing.T) {
	e := newEnv(t)
	a := e.create(alice, pinReq(catTraffic, "A"), http.StatusCreated)
	b := e.create(alice, pinReq(catTraffic, "B"), http.StatusCreated)
	infra := e.create(mod, pinReq(catInfra, "Bridge"), http.StatusCreated)
	e.deltas()

	for _, tc := range []struct {
		uid, pin int64
		want     int
	}{
		{bob, a.Id, http.StatusForbidden},
		{shadowMod, a.Id, http.StatusForbidden}, // shadowbanned moderator has no powers
		{alice, infra.Id, http.StatusForbidden},
		{bob, 99999, http.StatusNotFound},
	} {
		if c := e.remove(tc.uid, tc.pin); c != tc.want {
			t.Errorf("remove %d by %d: %d, want %d", tc.pin, tc.uid, c, tc.want)
		}
	}
	if d := e.deltas(); len(d) != 0 {
		t.Fatalf("rejected removes wrote rows: %v", d)
	}

	if c := e.remove(alice, a.Id); c != http.StatusNoContent {
		t.Fatalf("author remove: %d", c)
	}
	if c := e.remove(mod, b.Id); c != http.StatusNoContent {
		t.Fatalf("moderator remove: %d", c)
	}
	if c := e.remove(mod, infra.Id); c != http.StatusNoContent {
		t.Fatalf("moderator remove infra: %d", c)
	}
	d := e.deltas()
	wantReasons := []jsrv1.MapPinRemovalReason{
		jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_AUTHOR,
		jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_MODERATOR,
		jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_AUTHOR, // mod authored the infra pin
	}
	if len(d) != 3 {
		t.Fatalf("deltas: %v", d)
	}
	for i, want := range wantReasons {
		if len(d[i].Removed) != 1 || d[i].Removed[0].Reason != want || d[i].Removed[0].Version != 2 {
			t.Errorf("removal %d: %v", i, d[i])
		}
	}
	// Removing again is idempotent and silent.
	if c := e.remove(alice, a.Id); c != http.StatusNoContent || len(e.deltas()) != 0 {
		t.Fatal("second remove")
	}
	// Expired pins are left to the sweeper.
	c := e.create(bob, pinReq(catTraffic, "C"), http.StatusCreated)
	e.deltas()
	e.clock.Advance(TrafficTTL)
	if code := e.remove(bob, c.Id); code != http.StatusNoContent || len(e.deltas()) != 0 || e.stored(c.Id).Deleted() {
		t.Fatal("remove of expired pin")
	}
}

// ---------------------------------------------------------------------------
// GET /v1/map/pins

func TestListDeltaSync(t *testing.T) {
	e := newEnv(t)
	start := e.clock.Now()
	a := e.create(alice, pinReq(catTraffic, "A"), http.StatusCreated)
	b := e.create(bob, pinReq(catUtility, "B"), http.StatusCreated)

	full := e.list(carol, 0)
	if !full.FullSnapshot || len(full.Removed) != 0 || full.ServerTimeMs != start.UnixMilli() ||
		full.NextSinceMs != start.Add(-SyncOverlap).UnixMilli() {
		t.Fatalf("full: %v", full)
	}
	if got := ids(full.Pins); len(got) != 2 || got[0] != a.Id || got[1] != b.Id {
		t.Fatalf("full pins: %v", got)
	}

	// Vote on A (viewer-specific my_vote), remove B, let a new pin expire.
	e.clock.Advance(time.Minute)
	e.vote(carol, a.Id, 1, http.StatusOK)
	e.remove(bob, b.Id)
	c := e.create(dave, pinReq(catTraffic, "C"), http.StatusCreated)
	e.clock.Advance(TrafficTTL) // C expires (sweeper has not run); A was extended

	delta := e.list(carol, full.NextSinceMs)
	if delta.FullSnapshot {
		t.Fatal("delta flagged full")
	}
	if got := delta.Pins; len(got) != 1 || got[0].Id != a.Id || got[0].MyVote != 1 {
		t.Fatalf("delta pins: %v", got)
	}
	reasons := map[int64]jsrv1.MapPinRemovalReason{}
	for _, rm := range delta.Removed {
		reasons[rm.PinId] = rm.Reason
	}
	if reasons[b.Id] != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_AUTHOR ||
		reasons[c.Id] != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED || len(reasons) != 2 {
		t.Fatalf("delta removals: %v", delta.Removed)
	}

	// A cursor past the tombstone horizon gets a full snapshot.
	e.clock.Advance(TombstoneRetention)
	if !e.list(carol, delta.NextSinceMs).FullSnapshot {
		t.Fatal("stale cursor not full")
	}
	for _, q := range []string{"-1", "abc", "1.5"} {
		if w := e.do("GET", "/v1/map/pins?since="+q, carol, nil); w.Code != http.StatusBadRequest {
			t.Errorf("since=%s: %d", q, w.Code)
		}
	}
	if w := e.do("GET", "/v1/map/pins", carol, nil); w.Code != http.StatusOK {
		t.Fatalf("no since: %d", w.Code)
	}
}

// Regression (PR #51 review): when more than MaxListPins pins match, the
// cursor must not jump past the omitted pins, in delta and full mode.
func TestListTruncatedPageResumes(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now()
	base := now.Add(-time.Hour)
	const n = MaxListPins + 7
	want := map[int64]bool{}
	for i := range int64(n) {
		// 500 µs apart: pairs share a millisecond, including at the page edge.
		id := 100_000 + i
		e.store.pins[id] = &Pin{ID: id, AuthorID: bob, Category: catTraffic, Version: 1,
			UpdatedAt: base.Add(time.Duration(i) * 500 * time.Microsecond), ExpiresAt: now.Add(time.Hour)}
		want[id] = true
	}

	for _, tc := range []struct {
		name  string
		since int64
	}{{"full", 0}, {"delta", base.Add(-time.Minute).UnixMilli()}} {
		t.Run(tc.name, func(t *testing.T) {
			first := e.list(carol, tc.since)
			if len(first.Pins) != MaxListPins || first.FullSnapshot != (tc.since == 0) {
				t.Fatalf("first page: %d pins, full %v", len(first.Pins), first.FullSnapshot)
			}
			last := first.Pins[len(first.Pins)-1]
			if first.NextSinceMs >= last.UpdatedAtMs || first.NextSinceMs >= now.Add(-SyncOverlap).UnixMilli() {
				t.Fatalf("cursor %d not before last pin %d", first.NextSinceMs, last.UpdatedAtMs)
			}
			second := e.list(carol, first.NextSinceMs)
			if second.FullSnapshot || len(second.Pins) >= MaxListPins {
				t.Fatalf("second page: %d pins, full %v", len(second.Pins), second.FullSnapshot)
			}
			got := map[int64]bool{}
			for _, p := range append(first.Pins, second.Pins...) {
				got[p.Id] = true
			}
			for id := range want {
				if !got[id] {
					t.Fatalf("pin %d skipped by truncated sync (%d of %d seen)", id, len(got), len(want))
				}
			}
		})
	}
}

func TestNextSinceMs(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	overlap := now.Add(-SyncOverlap).UnixMilli()
	old := &Pin{UpdatedAt: now.Add(-time.Hour)}
	recent := &Pin{UpdatedAt: now.Add(-time.Second)}
	edge := &Pin{UpdatedAt: now.Add(-time.Hour).Truncate(time.Millisecond)}
	for _, tc := range []struct {
		name string
		res  ListResult
		want int64
	}{
		{"complete", ListResult{DBNow: now, Pins: []*Pin{old}}, overlap},
		{"truncated", ListResult{DBNow: now, Pins: []*Pin{recent, old}, Truncated: true}, old.UpdatedAt.UnixMilli() - 1},
		{"truncated on a millisecond", ListResult{DBNow: now, Pins: []*Pin{edge}, Truncated: true}, edge.UpdatedAt.UnixMilli() - 1},
		{"truncated within overlap", ListResult{DBNow: now, Pins: []*Pin{recent}, Truncated: true}, overlap},
	} {
		if got := nextSinceMs(tc.res); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}

// ---------------------------------------------------------------------------
// Sweeper

func TestSweeperBatchesRemovals(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)}
	store := newFakeStore(clock.Now)
	store.users[alice] = Viewer{ID: alice}
	store.users[shadow] = Viewer{ID: shadow, Shadowbanned: true}
	const due = 1203
	for i := range int64(due) {
		author := alice
		if i%100 == 0 {
			author = shadow
		}
		store.pins[i+1] = &Pin{ID: i + 1, AuthorID: author, Category: catTraffic, Version: 1,
			ExpiresAt: clock.Now().Add(-time.Duration(due-i) * time.Second)}
	}
	store.pins[5000] = &Pin{ID: 5000, AuthorID: alice, Category: catTraffic, Version: 1, ExpiresAt: clock.Now().Add(time.Minute)}
	store.pins[5001] = &Pin{ID: 5001, AuthorID: alice, Category: catInfra, Version: 1}
	ids := &counterIDs{}
	ids.n.Store(1 << 20)
	wake := make(chan struct{}, 1)
	s := NewSweeper(store, ids, wake, nil)

	if n := s.sweep(context.Background()); n != due {
		t.Fatalf("swept %d, want %d", n, due)
	}
	if store.expireCalls != 3 {
		t.Fatalf("ExpireDue calls = %d, want 3 (500, 500, 203)", store.expireCalls)
	}
	if len(store.outbox) != 3 {
		t.Fatalf("outbox rows = %d, want one per batch", len(store.outbox))
	}
	total := 0
	for _, row := range store.outbox {
		var f jsrv1.ServerFrame
		if err := proto.Unmarshal(row.Payload, &f); err != nil || row.Subject != natsub.MapDelta {
			t.Fatal(err, row.Subject)
		}
		for _, rm := range f.GetMapDelta().GetRemoved() {
			if store.pins[rm.PinId].AuthorID == shadow {
				t.Fatalf("shadowbanned pin %d broadcast", rm.PinId)
			}
			if rm.Reason != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED || rm.Version != 2 {
				t.Fatalf("removal: %v", rm)
			}
		}
		total += len(f.GetMapDelta().GetRemoved())
	}
	if want := due - 13; total != want { // ids 1, 101, ..., 1201 are shadowbanned
		t.Fatalf("broadcast %d removals, want %d", total, want)
	}
	if store.pins[5000].Deleted() || store.pins[5001].Deleted() {
		t.Fatal("swept a live or permanent pin")
	}
	select {
	case <-wake:
	default:
		t.Fatal("relay not woken")
	}

	// Only shadowbanned pins due: expired, but no outbox row.
	store.outbox = nil
	store.pins[6000] = &Pin{ID: 6000, AuthorID: shadow, Category: catTraffic, Version: 1, ExpiresAt: clock.Now()}
	if n := s.sweep(context.Background()); n != 1 || len(store.outbox) != 0 || !store.pins[6000].Deleted() {
		t.Fatalf("shadow-only batch: n=%d rows=%d", n, len(store.outbox))
	}
}

func TestSweeperRunAndPurge(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)}
	store := newFakeStore(clock.Now)
	store.users[alice] = Viewer{ID: alice}
	old := clock.Now().Add(-TombstoneRetention - time.Hour)
	store.pins[1] = &Pin{ID: 1, AuthorID: alice, Category: catTraffic, ExpiresAt: old, DeletedAt: old,
		RemovalReason: jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED}
	store.pins[2] = &Pin{ID: 2, AuthorID: alice, Category: catTraffic, ExpiresAt: old, DeletedAt: old,
		RemovalReason: jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED}
	store.openReports[2] = true
	recent := clock.Now().Add(-time.Hour)
	store.pins[3] = &Pin{ID: 3, AuthorID: alice, Category: catTraffic, ExpiresAt: recent, DeletedAt: recent,
		RemovalReason: jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED}
	store.pins[4] = &Pin{ID: 4, AuthorID: alice, Category: catTraffic, Version: 1, ExpiresAt: clock.Now()}

	s := NewSweeper(store, &counterIDs{}, nil, nil)
	s.now = clock.Now
	s.interval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		store.mu.Lock()
		calls, swept := store.expireCalls, store.pins[4].Deleted()
		store.mu.Unlock()
		if calls >= 3 && swept {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sweeper did not run")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done

	if len(store.purged) != 1 || store.purged[0] != 1 {
		t.Fatalf("purged %v, want [1] (2 has an open report, 3 is recent)", store.purged)
	}
	// The purge runs hourly, not on every tick.
	if s.lastPurge != clock.Now() {
		t.Fatal("lastPurge not recorded")
	}
}

func TestNewRequiresDependencies(t *testing.T) {
	store := newFakeStore(time.Now)
	l, _ := httpx.NewMemoryRateLimiter(httpx.Limit{Burst: 1, Interval: time.Second}, nil)
	for _, cfg := range []Config{
		{IDs: &counterIDs{}, CreateRate: l, VoteRate: l},
		{Store: store, CreateRate: l, VoteRate: l},
		{Store: store, IDs: &counterIDs{}, VoteRate: l},
		{Store: store, IDs: &counterIDs{}, CreateRate: l},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("New(%+v) accepted", cfg)
		}
	}
}
