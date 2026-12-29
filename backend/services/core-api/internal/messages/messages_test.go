package messages

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
)

// Fixture IDs.
const (
	community = int64(10)
	otherComm = int64(20)

	chText     = int64(101)
	chAnnounce = int64(103)
	chVoice    = int64(104)
	chSlow     = int64(105)
	chOther    = int64(201) // in otherComm

	alice    = int64(1) // member
	bob      = int64(2) // member
	mod      = int64(3) // moderator
	admin    = int64(4) // admin
	outsider = int64(5) // not a member of community
	shadow   = int64(6) // shadowbanned member
	muted    = int64(7) // muted for another hour
	unmuted  = int64(8) // mute expired
	reader   = int64(9) // read-only member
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

type env struct {
	t     *testing.T
	store *fakeStore
	clock *testClock
	wake  chan struct{}
	mux   *http.ServeMux
	h     *Handler
}

type ctxKey struct{}

const testUserHeader = "X-Test-User"

func newEnv(t *testing.T) *env {
	t.Helper()
	clock := &testClock{t: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)}
	store := newFakeStore(clock.Now)

	// Snowflake clock advances 1 ms per ID so IDs are unique and ordered.
	var tick atomic.Int64
	ids, err := snowflake.New(1, snowflake.WithClock(func() time.Time {
		return clock.Now().Add(time.Duration(tick.Add(1)) * time.Millisecond)
	}))
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []*fakeChannel{
		{ID: chText, CommunityID: community, Kind: rbac.ChannelKindText},
		{ID: chAnnounce, CommunityID: community, Kind: rbac.ChannelKindAnnouncement},
		{ID: chVoice, CommunityID: community, Kind: rbac.ChannelKindVoice},
		{ID: chSlow, CommunityID: community, Kind: rbac.ChannelKindText, SlowmodeSec: 10},
		{ID: chOther, CommunityID: otherComm, Kind: rbac.ChannelKindText},
	} {
		store.channels[c.ID] = c
	}
	for id := alice; id <= reader; id++ {
		store.users[id] = Author{ID: id, Handle: "user" + strconv.FormatInt(id, 10), DisplayName: "User " + strconv.FormatInt(id, 10)}
	}
	sb := store.users[shadow]
	sb.Shadowbanned = true
	store.users[shadow] = sb

	member := func(uid int64, bits uint64, mutedUntil time.Time) {
		store.members[[2]int64{community, uid}] = &fakeMember{RoleBits: bits, MutedUntil: mutedUntil}
	}
	member(alice, rbac.RoleMember, time.Time{})
	member(bob, rbac.RoleMember, time.Time{})
	member(mod, rbac.RoleModerator, time.Time{})
	member(admin, rbac.RoleAdmin, time.Time{})
	member(shadow, rbac.RoleMember, time.Time{})
	member(muted, rbac.RoleMember, clock.Now().Add(time.Hour))
	member(unmuted, rbac.RoleMember, clock.Now().Add(-time.Second))
	member(reader, rbac.PermRead, time.Time{})
	store.members[[2]int64{otherComm, outsider}] = &fakeMember{RoleBits: rbac.RoleMember}

	wake := make(chan struct{}, 1)
	h, err := New(Config{
		Store:      store,
		IDs:        ids,
		Slowmode:   NewMemorySlowmode(clock.Now),
		OutboxWake: wake,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:        clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	authMw := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if v := r.Header.Get(testUserHeader); v != "" {
				uid, _ := strconv.ParseInt(v, 10, 64)
				r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, uid))
			}
			next.ServeHTTP(w, r)
		})
	}
	h.RegisterRoutes(mux, authMw, func(ctx context.Context) (int64, bool) {
		uid, ok := ctx.Value(ctxKey{}).(int64)
		return uid, ok
	})
	return &env{t: t, store: store, clock: clock, wake: wake, mux: mux, h: h}
}

// do sends a binary-protobuf request as uid (0 = anonymous).
func (e *env) do(method, path string, uid int64, body proto.Message) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader = http.NoBody
	if body != nil {
		b, err := proto.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/x-protobuf")
	if uid != 0 {
		req.Header.Set(testUserHeader, strconv.FormatInt(uid, 10))
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func (e *env) send(uid int64, req *jsrv1.SendMessageRequest) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodPost, "/v1/messages", uid, req)
}

// mustSend posts a text message and returns the created Message.
func (e *env) mustSend(uid, channelID int64, body string) *jsrv1.Message {
	e.t.Helper()
	rec := e.send(uid, &jsrv1.SendMessageRequest{ChannelId: channelID, ClientNonce: uuid.NewString(), Body: body})
	return decodeMessage(e.t, rec, http.StatusCreated)
}

func (e *env) drainWake() bool {
	select {
	case <-e.wake:
		return true
	default:
		return false
	}
}

func decode[T proto.Message](t *testing.T, rec *httptest.ResponseRecorder, status int, msg T) T {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, status, rec.Body.String())
	}
	if err := proto.Unmarshal(rec.Body.Bytes(), msg); err != nil {
		t.Fatalf("decode %T: %v", msg, err)
	}
	return msg
}

func decodeMessage(t *testing.T, rec *httptest.ResponseRecorder, status int) *jsrv1.Message {
	t.Helper()
	return decode(t, rec, status, &jsrv1.Message{})
}

func expectError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, status, rec.Body.String())
	}
	if code != "" && !strings.Contains(rec.Body.String(), `"code":"`+code+`"`) {
		t.Fatalf("body = %s, want code %q", rec.Body.String(), code)
	}
}

func frame(t *testing.T, ev OutboxEvent) *jsrv1.ServerFrame {
	t.Helper()
	var f jsrv1.ServerFrame
	if err := proto.Unmarshal(ev.Payload, &f); err != nil {
		t.Fatalf("outbox payload is not a ServerFrame: %v", err)
	}
	return &f
}

// ---------------------------------------------------------------------------
// Send

func TestSendCreatesMessageWithOutboxEventAndWake(t *testing.T) {
	e := newEnv(t)
	nonce := uuid.NewString()
	rec := e.send(alice, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: nonce, Body: "hello steel city"})
	msg := decodeMessage(t, rec, http.StatusCreated)

	if msg.Id <= 0 || msg.ChannelId != chText || msg.AuthorId != alice || msg.ClientNonce != nonce ||
		msg.Body != "hello steel city" || msg.AuthorHandle != "user1" {
		t.Fatalf("unexpected message: %v", msg)
	}
	if want := snowflake.ExtractTime(msg.Id).UnixMilli(); msg.CreatedAtMs != want {
		t.Fatalf("created_at_ms = %d, want %d", msg.CreatedAtMs, want)
	}
	if e.store.stored(msg.Id) == nil {
		t.Fatal("message not stored")
	}
	if got := e.store.lastMessageID(chText); got != msg.Id {
		t.Fatalf("channels.last_message_id = %d, want %d", got, msg.Id)
	}
	if rs := e.store.readState(alice, chText); rs.LastReadID != msg.Id {
		t.Fatalf("sender read state = %+v, want last_read_id %d", rs, msg.Id)
	}

	events := e.store.outboxEvents()
	if len(events) != 1 {
		t.Fatalf("outbox has %d events, want 1", len(events))
	}
	if events[0].Subject != natsub.ChannelMsg(chText) || events[0].ID <= 0 || events[0].ID == msg.Id {
		t.Fatalf("outbox event = {id %d, subject %q}", events[0].ID, events[0].Subject)
	}
	created := frame(t, events[0]).GetMessageCreated()
	if created == nil || !proto.Equal(created.Message, msg) {
		t.Fatalf("outbox frame = %v, want MessageCreated{%v}", frame(t, events[0]), msg)
	}
	if !e.drainWake() {
		t.Fatal("outbox wake channel was not signalled")
	}
}

func TestSendIdempotentRetryReturnsSameMessage(t *testing.T) {
	e := newEnv(t)
	req := &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "once"}
	first := decodeMessage(t, e.send(alice, req), http.StatusCreated)
	e.drainWake()

	second := decodeMessage(t, e.send(alice, req), http.StatusOK)
	if !proto.Equal(first, second) {
		t.Fatalf("retry returned %v, want %v", second, first)
	}
	if n := e.store.messageCount(); n != 1 {
		t.Fatalf("%d messages stored, want 1", n)
	}
	if n := len(e.store.outboxEvents()); n != 1 {
		t.Fatalf("%d outbox events, want 1 (no duplicate event)", n)
	}
	if e.drainWake() {
		t.Fatal("replay signalled the outbox")
	}
	if e.store.nonceHits != 1 {
		t.Fatalf("FindByNonce hits = %d, want 1 (checked before the write)", e.store.nonceHits)
	}

	// The same nonce from another author or channel is a different message.
	decodeMessage(t, e.send(bob, req), http.StatusCreated)
	other := proto.Clone(req).(*jsrv1.SendMessageRequest)
	other.ChannelId = chSlow
	decodeMessage(t, e.send(alice, other), http.StatusCreated)
	if n := e.store.messageCount(); n != 3 {
		t.Fatalf("%d messages stored, want 3", n)
	}
}

func TestSendIdempotentUnderConcurrentRetries(t *testing.T) {
	e := newEnv(t)
	req := &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "racing"}
	const n = 32
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		ids    = map[int64]int{}
		status = map[int]int{}
	)
	for range n {
		wg.Go(func() {
			rec := e.send(alice, req)
			var m jsrv1.Message
			_ = proto.Unmarshal(rec.Body.Bytes(), &m)
			mu.Lock()
			ids[m.Id]++
			status[rec.Code]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if len(ids) != 1 || status[http.StatusCreated] != 1 || status[http.StatusOK] != n-1 {
		t.Fatalf("ids = %v, statuses = %v; want one ID, one 201 and %d 200s", ids, status, n-1)
	}
	if e.store.messageCount() != 1 || len(e.store.outboxEvents()) != 1 {
		t.Fatalf("messages = %d, outbox = %d; want 1 and 1", e.store.messageCount(), len(e.store.outboxEvents()))
	}
}

func TestSendRetryLosingSlowmodeSlotToItsOriginalGets200(t *testing.T) {
	e := newEnv(t)
	req := &jsrv1.SendMessageRequest{ChannelId: chSlow, ClientNonce: uuid.NewString(), Body: "racing slowly"}
	first := decodeMessage(t, e.send(alice, req), http.StatusCreated)

	// Simulate the race where the retry's idempotency pre-check ran before
	// the original committed: the retry then finds the slowmode slot taken.
	e.store.staleNonceLookups = 1
	again := decodeMessage(t, e.send(alice, req), http.StatusOK)
	if again.Id != first.Id {
		t.Fatalf("retry id = %d, want %d", again.Id, first.Id)
	}
	if e.store.messageCount() != 1 || len(e.store.outboxEvents()) != 1 {
		t.Fatal("retry wrote a duplicate")
	}
}

func TestSendIdempotentReplayBypassesSlowmode(t *testing.T) {
	e := newEnv(t)
	req := &jsrv1.SendMessageRequest{ChannelId: chSlow, ClientNonce: uuid.NewString(), Body: "slow"}
	first := decodeMessage(t, e.send(alice, req), http.StatusCreated)
	// The client never saw the 201 and retries inside the slowmode window.
	again := decodeMessage(t, e.send(alice, req), http.StatusOK)
	if again.Id != first.Id {
		t.Fatalf("replay id = %d, want %d", again.Id, first.Id)
	}
}

func TestSendRBAC(t *testing.T) {
	cases := []struct {
		name    string
		uid     int64
		channel int64
		status  int
		code    string
	}{
		{"member text", alice, chText, http.StatusCreated, ""},
		{"member announcement", alice, chAnnounce, http.StatusForbidden, "forbidden"},
		{"moderator announcement", mod, chAnnounce, http.StatusForbidden, "forbidden"},
		{"admin announcement", admin, chAnnounce, http.StatusCreated, ""},
		{"admin voice", admin, chVoice, http.StatusForbidden, "forbidden"},
		{"read-only member", reader, chText, http.StatusForbidden, "forbidden"},
		{"non-member", outsider, chText, http.StatusNotFound, CodeNotFound},
		{"unknown channel", alice, 999, http.StatusNotFound, CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			rec := e.send(tc.uid, &jsrv1.SendMessageRequest{ChannelId: tc.channel, ClientNonce: uuid.NewString(), Body: "hi"})
			if tc.status == http.StatusCreated {
				decodeMessage(t, rec, http.StatusCreated)
				return
			}
			expectError(t, rec, tc.status, tc.code)
			if e.store.messageCount() != 0 || len(e.store.outboxEvents()) != 0 {
				t.Fatal("rejected send wrote state")
			}
		})
	}
}

func TestSendRejectsMutedMember(t *testing.T) {
	e := newEnv(t)
	rec := e.send(muted, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "let me talk"})
	expectError(t, rec, http.StatusForbidden, CodeMuted)
	if e.store.messageCount() != 0 || len(e.store.outboxEvents()) != 0 || e.drainWake() {
		t.Fatal("muted send wrote state or woke the relay")
	}

	// An expired mute no longer applies.
	decodeMessage(t, e.send(unmuted, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "back"}), http.StatusCreated)

	// Once the clock passes muted_until, the muted member can post again.
	e.clock.Advance(time.Hour)
	decodeMessage(t, e.send(muted, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "free"}), http.StatusCreated)
}

func TestSendShadowbanIsolation(t *testing.T) {
	e := newEnv(t)
	before := e.store.lastMessageID(chText)
	rec := e.send(shadow, &jsrv1.SendMessageRequest{
		ChannelId: chText, ClientNonce: uuid.NewString(), Body: "spam @bob", Mentions: []int64{bob},
	})
	msg := decodeMessage(t, rec, http.StatusCreated)

	// The write itself succeeds and the author sees their message.
	if e.store.stored(msg.Id) == nil {
		t.Fatal("shadowbanned message was not stored")
	}
	if rs := e.store.readState(shadow, chText); rs.LastReadID != msg.Id {
		t.Fatalf("author read state = %+v", rs)
	}
	// Nothing leaks to anyone else.
	if n := len(e.store.outboxEvents()); n != 0 {
		t.Fatalf("outbox has %d events for a shadowbanned author, want 0", n)
	}
	if e.drainWake() {
		t.Fatal("shadowbanned send woke the relay")
	}
	if got := e.store.lastMessageID(chText); got != before {
		t.Fatalf("channels.last_message_id moved to %d; others would see an unread badge", got)
	}
	if rs := e.store.readState(bob, chText); rs.MentionCount != 0 {
		t.Fatalf("bob mention_count = %d, want 0", rs.MentionCount)
	}

	bobView := decode(t, e.do(http.MethodGet, fmt.Sprintf("/v1/channels/%d/history", chText), bob, nil), http.StatusOK, &jsrv1.HistoryResponse{})
	if len(bobView.Messages) != 0 {
		t.Fatalf("bob's history shows %d shadowbanned messages", len(bobView.Messages))
	}
	ownView := decode(t, e.do(http.MethodGet, fmt.Sprintf("/v1/channels/%d/history", chText), shadow, nil), http.StatusOK, &jsrv1.HistoryResponse{})
	if len(ownView.Messages) != 1 || ownView.Messages[0].Id != msg.Id {
		t.Fatalf("author's history = %v, want their message", ownView.Messages)
	}

	// Others cannot reply to, react to or even find the hidden message.
	expectError(t, e.send(bob, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "re", ReplyToId: msg.Id}), http.StatusBadRequest, CodeInvalidArgument)
	expectError(t, e.do(http.MethodPut, fmt.Sprintf("/v1/messages/%d/reactions", msg.Id), bob,
		&jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: "👍"}), http.StatusNotFound, CodeNotFound)
	expectError(t, e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d?channel_id=%d", msg.Id, chText), bob, nil), http.StatusNotFound, CodeNotFound)

	// Edits, reactions and deletes by the shadowbanned author stay silent too.
	decodeMessage(t, e.do(http.MethodPatch, fmt.Sprintf("/v1/messages/%d", msg.Id), shadow,
		&jsrv1.EditMessageRequest{ChannelId: chText, Body: "edited spam"}), http.StatusOK)
	decode(t, e.do(http.MethodPut, fmt.Sprintf("/v1/messages/%d/reactions", msg.Id), shadow,
		&jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: "🔥"}), http.StatusOK, &jsrv1.ReactionUpdated{})
	if rec := e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d?channel_id=%d", msg.Id, chText), shadow, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rec.Code)
	}
	if n := len(e.store.outboxEvents()); n != 0 {
		t.Fatalf("outbox has %d events after shadowbanned edit/react/delete, want 0", n)
	}
	if e.drainWake() {
		t.Fatal("shadowbanned writes woke the relay")
	}
}

func TestShadowbannedModeratorCannotDeleteOthers(t *testing.T) {
	e := newEnv(t)
	e.store.members[[2]int64{community, shadow}].RoleBits = rbac.RoleModerator
	msg := e.mustSend(alice, chText, "still visible")
	e.drainWake()
	before := len(e.store.outboxEvents())
	path := fmt.Sprintf("/v1/messages/%d", msg.Id)
	expectError(t, e.do(http.MethodDelete, fmt.Sprintf("%s?channel_id=%d", path, chText), shadow, nil), http.StatusForbidden, "forbidden")
	if e.store.stored(msg.Id).Deleted() {
		t.Fatal("shadowbanned moderator deleted another user's message")
	}
	decode(t, e.do(http.MethodPut, path+"/reactions", shadow,
		&jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: "🔥"}), http.StatusOK, &jsrv1.ReactionUpdated{})
	if len(e.store.outboxEvents()) != before || e.drainWake() {
		t.Fatal("shadowbanned moderator emitted an event or woke the relay")
	}
}

func TestSendSlowmode(t *testing.T) {
	e := newEnv(t)
	decodeMessage(t, e.send(alice, &jsrv1.SendMessageRequest{ChannelId: chSlow, ClientNonce: uuid.NewString(), Body: "1"}), http.StatusCreated)

	e.clock.Advance(3 * time.Second)
	rec := e.send(alice, &jsrv1.SendMessageRequest{ChannelId: chSlow, ClientNonce: uuid.NewString(), Body: "2"})
	expectError(t, rec, http.StatusTooManyRequests, CodeSlowmode)
	if got := rec.Header().Get("Retry-After"); got != "7" {
		t.Fatalf("Retry-After = %q, want 7", got)
	}
	if e.store.messageCount() != 1 || len(e.store.outboxEvents()) != 1 {
		t.Fatal("slowmode rejection wrote state")
	}

	// Slowmode is per user and per channel.
	decodeMessage(t, e.send(bob, &jsrv1.SendMessageRequest{ChannelId: chSlow, ClientNonce: uuid.NewString(), Body: "bob"}), http.StatusCreated)
	decodeMessage(t, e.send(alice, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "elsewhere"}), http.StatusCreated)

	e.clock.Advance(7 * time.Second)
	decodeMessage(t, e.send(alice, &jsrv1.SendMessageRequest{ChannelId: chSlow, ClientNonce: uuid.NewString(), Body: "3"}), http.StatusCreated)
}

func TestSendFailureReleasesSlowmode(t *testing.T) {
	e := newEnv(t)
	e.store.createErr = errors.New("db down")
	expectError(t, e.send(alice, &jsrv1.SendMessageRequest{ChannelId: chSlow, ClientNonce: uuid.NewString(), Body: "x"}), http.StatusInternalServerError, "internal")
	e.store.createErr = nil
	decodeMessage(t, e.send(alice, &jsrv1.SendMessageRequest{ChannelId: chSlow, ClientNonce: uuid.NewString(), Body: "x"}), http.StatusCreated)
	if e.drainWake(); len(e.store.outboxEvents()) != 1 {
		t.Fatal("expected exactly the successful send in the outbox")
	}
}

func TestSendValidation(t *testing.T) {
	ok := uuid.NewString()
	cases := []struct {
		name string
		req  *jsrv1.SendMessageRequest
		want int
	}{
		{"empty body", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: ok}, http.StatusBadRequest},
		{"whitespace body", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: ok, Body: " \n\t "}, http.StatusBadRequest},
		{"4001 characters", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: ok, Body: strings.Repeat("a", 4001)}, http.StatusBadRequest},
		{"4000 multibyte characters", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: ok, Body: strings.Repeat("€", 4000)}, http.StatusCreated},
		{"1 character", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: ok, Body: "a"}, http.StatusCreated},
		{"NUL byte", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: ok, Body: "a\x00b"}, http.StatusBadRequest},
		{"missing nonce", &jsrv1.SendMessageRequest{ChannelId: chText, Body: "a"}, http.StatusBadRequest},
		{"bad nonce", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: "not-a-uuid", Body: "a"}, http.StatusBadRequest},
		{"nil nonce", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.Nil.String(), Body: "a"}, http.StatusBadRequest},
		{"missing channel", &jsrv1.SendMessageRequest{ClientNonce: ok, Body: "a"}, http.StatusBadRequest},
		{"unknown reply", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: ok, Body: "a", ReplyToId: 12345}, http.StatusBadRequest},
		{"too many mentions", &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: ok, Body: "a", Mentions: make([]int64, MaxMentions+1)}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			rec := e.send(alice, tc.req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want != http.StatusCreated && e.store.messageCount() != 0 {
				t.Fatal("invalid send was stored")
			}
		})
	}
}

func TestSendRejectsInvalidUTF8(t *testing.T) {
	// proto.Marshal refuses invalid UTF-8 in proto3 strings, so build the
	// wire bytes by hand as a hostile client would.
	var b []byte
	b = protowire.AppendTag(b, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(chText))
	b = protowire.AppendTag(b, 2, protowire.BytesType)
	b = protowire.AppendString(b, uuid.NewString())
	b = protowire.AppendTag(b, 3, protowire.BytesType)
	b = protowire.AppendString(b, "a\xffb")
	e := newEnv(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set(testUserHeader, "1")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	expectError(t, rec, http.StatusBadRequest, "")
	if e.store.messageCount() != 0 {
		t.Fatal("invalid UTF-8 was stored")
	}
	if err := validateBody("a\xffb"); err == nil {
		t.Fatal("validateBody accepted invalid UTF-8")
	}
}

func TestSendMalformedBody(t *testing.T) {
	e := newEnv(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("\xff\xff\xff"))
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set(testUserHeader, "1")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	expectError(t, rec, http.StatusBadRequest, "bad_request")
}

func TestSendAcceptsJSON(t *testing.T) {
	e := newEnv(t)
	body := fmt.Sprintf(`{"channelId":"%d","clientNonce":%q,"body":"json works"}`, chText, uuid.NewString())
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(testUserHeader, "1")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"json works"`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestSendRequiresAuthentication(t *testing.T) {
	e := newEnv(t)
	expectError(t, e.send(0, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "x"}), http.StatusUnauthorized, CodeUnauthenticated)
	expectError(t, e.do(http.MethodGet, "/v1/channels/101/history", 0, nil), http.StatusUnauthorized, CodeUnauthenticated)
}

func TestSendMentionsFilteredAndNotified(t *testing.T) {
	e := newEnv(t)
	rec := e.send(alice, &jsrv1.SendMessageRequest{
		ChannelId: chText, ClientNonce: uuid.NewString(), Body: "@bob @mod",
		Mentions: []int64{bob, outsider, alice, bob, mod, -4, 0},
	})
	msg := decodeMessage(t, rec, http.StatusCreated)
	if got := fmt.Sprint(msg.Mentions); got != fmt.Sprint([]int64{bob, mod}) {
		t.Fatalf("mentions = %s, want [bob mod] (members only, no self, no dups)", got)
	}

	events := e.store.outboxEvents()
	if len(events) != 2 {
		t.Fatalf("outbox has %d events, want channel + notify", len(events))
	}
	if events[0].Subject != natsub.ChannelMsg(chText) || events[1].Subject != natsub.NotifyPush {
		t.Fatalf("subjects = %q, %q", events[0].Subject, events[1].Subject)
	}
	if events[0].ID == events[1].ID {
		t.Fatal("outbox events share an ID")
	}
	notify := frame(t, events[1]).GetMessageCreated()
	if notify == nil || notify.Message.Id != msg.Id || fmt.Sprint(notify.Message.Mentions) != fmt.Sprint(msg.Mentions) {
		t.Fatalf("notify payload = %v", frame(t, events[1]))
	}
	for _, uid := range []int64{bob, mod} {
		if rs := e.store.readState(uid, chText); rs.MentionCount != 1 {
			t.Fatalf("user %d mention_count = %d, want 1", uid, rs.MentionCount)
		}
	}
	if rs := e.store.readState(outsider, chText); rs.MentionCount != 0 {
		t.Fatal("non-member got a mention counter")
	}

	// Without mentions there is no notify event.
	e.mustSend(alice, chText, "plain")
	if n := len(e.store.outboxEvents()); n != 3 {
		t.Fatalf("outbox has %d events, want 3", n)
	}
}

func TestSendWithAttachments(t *testing.T) {
	e := newEnv(t)
	e.store.media["u/1/cat.webp"] = fakeMedia{Media{ObjectKey: "u/1/cat.webp", ContentType: "image/webp", SizeBytes: 2048}, alice}
	e.store.media["u/2/dog.webp"] = fakeMedia{Media{ObjectKey: "u/2/dog.webp", ContentType: "image/webp", SizeBytes: 4096}, bob}

	att := &jsrv1.Attachment{ObjectKey: "u/1/cat.webp", Url: "https://evil.example/x", ContentType: "text/html", SizeBytes: 1, Width: 640, Height: 480, Blurhash: "LEHV6n"}
	msg := decodeMessage(t, e.send(alice, &jsrv1.SendMessageRequest{
		ChannelId: chText, ClientNonce: uuid.NewString(), Attachments: []*jsrv1.Attachment{att},
	}), http.StatusCreated)
	if len(msg.Attachments) != 1 {
		t.Fatalf("attachments = %v", msg.Attachments)
	}
	got := msg.Attachments[0]
	if got.Url != "" || got.ContentType != "image/webp" || got.SizeBytes != 2048 || got.Width != 640 || got.Blurhash != "LEHV6n" {
		t.Fatalf("attachment = %v; url/content_type/size must come from the server", got)
	}

	// Someone else's upload.
	expectError(t, e.send(alice, &jsrv1.SendMessageRequest{
		ChannelId: chText, ClientNonce: uuid.NewString(), Attachments: []*jsrv1.Attachment{{ObjectKey: "u/2/dog.webp"}},
	}), http.StatusBadRequest, CodeInvalidArgument)
	// Read-only members lack PermUpload (and PermSend).
	expectError(t, e.send(reader, &jsrv1.SendMessageRequest{
		ChannelId: chText, ClientNonce: uuid.NewString(), Attachments: []*jsrv1.Attachment{{ObjectKey: "u/1/cat.webp"}},
	}), http.StatusForbidden, "forbidden")
	// Too many.
	many := make([]*jsrv1.Attachment, MaxAttachments+1)
	for i := range many {
		many[i] = &jsrv1.Attachment{ObjectKey: "k" + strconv.Itoa(i)}
	}
	expectError(t, e.send(alice, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Attachments: many}), http.StatusBadRequest, CodeInvalidArgument)
}

func TestSendReply(t *testing.T) {
	e := newEnv(t)
	parent := e.mustSend(alice, chText, "question")
	reply := decodeMessage(t, e.send(bob, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "answer", ReplyToId: parent.Id}), http.StatusCreated)
	if reply.ReplyToId != parent.Id {
		t.Fatalf("reply_to_id = %d, want %d", reply.ReplyToId, parent.Id)
	}
	// A reply target from another channel is rejected.
	expectError(t, e.send(bob, &jsrv1.SendMessageRequest{ChannelId: chSlow, ClientNonce: uuid.NewString(), Body: "x", ReplyToId: parent.Id}), http.StatusBadRequest, CodeInvalidArgument)
}

func TestSendDoesNotBlockOnFullWakeChannel(t *testing.T) {
	e := newEnv(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 5 { // wake has capacity 1 and nobody drains it
			e.mustSend(alice, chText, "x")
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("send blocked on the outbox wake channel")
	}
}

// ---------------------------------------------------------------------------
// Edit

func TestEditMessage(t *testing.T) {
	e := newEnv(t)
	msg := e.mustSend(alice, chText, "frist")
	e.drainWake()
	e.clock.Advance(time.Minute)

	path := fmt.Sprintf("/v1/messages/%d", msg.Id)
	edited := decodeMessage(t, e.do(http.MethodPatch, path, alice, &jsrv1.EditMessageRequest{ChannelId: chText, MessageId: msg.Id, Body: "first @bob", Mentions: []int64{bob}}), http.StatusOK)
	if edited.Body != "first @bob" || edited.EditedAtMs != e.clock.Now().UnixMilli() || edited.Id != msg.Id {
		t.Fatalf("edited = %v", edited)
	}
	if fmt.Sprint(edited.Mentions) != fmt.Sprint([]int64{bob}) {
		t.Fatalf("mentions = %v", edited.Mentions)
	}
	events := e.store.outboxEvents()
	if len(events) != 2 || events[1].Subject != natsub.ChannelMsg(chText) {
		t.Fatalf("outbox = %v", events)
	}
	upd := frame(t, events[1]).GetMessageUpdated()
	if upd == nil || upd.Message.Body != "first @bob" || upd.Message.EditedAtMs == 0 {
		t.Fatalf("outbox frame = %v, want MessageUpdated", frame(t, events[1]))
	}
	if !e.drainWake() {
		t.Fatal("edit did not wake the relay")
	}

	// Only the author may edit; moderators cannot rewrite others' words.
	for _, uid := range []int64{bob, mod, admin} {
		expectError(t, e.do(http.MethodPatch, path, uid, &jsrv1.EditMessageRequest{ChannelId: chText, Body: "pwned"}), http.StatusForbidden, "forbidden")
	}
	expectError(t, e.do(http.MethodPatch, path, outsider, &jsrv1.EditMessageRequest{ChannelId: chText, Body: "x"}), http.StatusNotFound, CodeNotFound)
	expectError(t, e.do(http.MethodPatch, path, alice, &jsrv1.EditMessageRequest{ChannelId: chText, Body: "  "}), http.StatusBadRequest, CodeInvalidArgument)
	expectError(t, e.do(http.MethodPatch, path, alice, &jsrv1.EditMessageRequest{ChannelId: chText, MessageId: msg.Id + 1, Body: "x"}), http.StatusBadRequest, CodeInvalidArgument)
	expectError(t, e.do(http.MethodPatch, path, alice, &jsrv1.EditMessageRequest{Body: "x"}), http.StatusBadRequest, CodeInvalidArgument)
	expectError(t, e.do(http.MethodPatch, "/v1/messages/999", alice, &jsrv1.EditMessageRequest{ChannelId: chText, Body: "x"}), http.StatusNotFound, CodeNotFound)
	expectError(t, e.do(http.MethodPatch, "/v1/messages/abc", alice, &jsrv1.EditMessageRequest{ChannelId: chText, Body: "x"}), http.StatusBadRequest, CodeInvalidArgument)

	// Deleted messages cannot be edited.
	if rec := e.do(http.MethodDelete, fmt.Sprintf("%s?channel_id=%d", path, chText), alice, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete status %d", rec.Code)
	}
	expectError(t, e.do(http.MethodPatch, path, alice, &jsrv1.EditMessageRequest{ChannelId: chText, Body: "zombie"}), http.StatusNotFound, CodeNotFound)
	if n := len(e.store.outboxEvents()); n != 3 {
		t.Fatalf("outbox has %d events, want create+update+delete", n)
	}
}

func TestEditRejectsMutedAuthor(t *testing.T) {
	e := newEnv(t)
	msg := e.mustSend(alice, chText, "before mute")
	e.store.members[[2]int64{community, alice}].MutedUntil = e.clock.Now().Add(time.Minute)
	expectError(t, e.do(http.MethodPatch, fmt.Sprintf("/v1/messages/%d", msg.Id), alice,
		&jsrv1.EditMessageRequest{ChannelId: chText, Body: "sneaky"}), http.StatusForbidden, CodeMuted)
}

// ---------------------------------------------------------------------------
// Delete

func TestDeleteMessage(t *testing.T) {
	e := newEnv(t)
	byAlice := e.mustSend(alice, chText, "mine")
	byBob := e.mustSend(bob, chText, "rule-breaking")
	e.drainWake()

	// A regular member cannot delete someone else's message.
	expectError(t, e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d?channel_id=%d", byAlice.Id, chText), bob, nil), http.StatusForbidden, "forbidden")

	// The author can (channel in the query string).
	if rec := e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d?channel_id=%d", byAlice.Id, chText), alice, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("author delete status = %d: %s", rec.Code, rec.Body.String())
	}
	// A moderator (PermDeleteOthers) can, here with a DeleteMessageRequest body
	// as the KMP client sends it.
	if rec := e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d", byBob.Id), mod, &jsrv1.DeleteMessageRequest{ChannelId: chText, MessageId: byBob.Id}); rec.Code != http.StatusNoContent {
		t.Fatalf("moderator delete status = %d: %s", rec.Code, rec.Body.String())
	}
	if !e.drainWake() {
		t.Fatal("delete did not wake the relay")
	}

	events := e.store.outboxEvents()[2:]
	if len(events) != 2 {
		t.Fatalf("delete events = %d, want 2", len(events))
	}
	for i, want := range []int64{byAlice.Id, byBob.Id} {
		del := frame(t, events[i]).GetMessageDeleted()
		if del == nil || del.MessageId != want || del.ChannelId != chText || events[i].Subject != natsub.ChannelMsg(chText) {
			t.Fatalf("event %d = %v on %q", i, frame(t, events[i]), events[i].Subject)
		}
	}
	if e.store.stored(byAlice.Id).DeletedAt.IsZero() {
		t.Fatal("deleted_at not set (soft delete)")
	}

	// Deleting again is a no-op without another event.
	if rec := e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d?channel_id=%d", byAlice.Id, chText), alice, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("repeat delete status = %d", rec.Code)
	}
	if n := len(e.store.outboxEvents()); n != 4 {
		t.Fatalf("outbox has %d events after repeat delete, want 4", n)
	}

	// History keeps a tombstone without content.
	hist := decode(t, e.do(http.MethodGet, fmt.Sprintf("/v1/channels/%d/history", chText), bob, nil), http.StatusOK, &jsrv1.HistoryResponse{})
	for _, m := range hist.Messages {
		if !m.Deleted || m.Body != "" {
			t.Fatalf("tombstone = %v", m)
		}
	}

	expectError(t, e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d?channel_id=%d", byAlice.Id, chText), outsider, nil), http.StatusNotFound, CodeNotFound)
	expectError(t, e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d", byAlice.Id), alice, nil), http.StatusBadRequest, CodeInvalidArgument)
	expectError(t, e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d?channel_id=x", byAlice.Id), alice, nil), http.StatusBadRequest, CodeInvalidArgument)
	expectError(t, e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/999?channel_id=%d", chText), alice, nil), http.StatusNotFound, CodeNotFound)
}

func TestAdminCanDeleteOthers(t *testing.T) {
	e := newEnv(t)
	msg := e.mustSend(alice, chText, "x")
	if rec := e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d?channel_id=%d", msg.Id, chText), admin, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("admin delete status = %d", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// Reactions

func TestToggleReaction(t *testing.T) {
	e := newEnv(t)
	msg := e.mustSend(alice, chText, "react to me")
	e.drainWake()
	path := fmt.Sprintf("/v1/messages/%d/reactions", msg.Id)
	toggle := func(method string, uid int64, emoji string) *httptest.ResponseRecorder {
		return e.do(method, path, uid, &jsrv1.ToggleReactionRequest{ChannelId: chText, MessageId: msg.Id, Emoji: emoji})
	}

	r1 := decode(t, toggle(http.MethodPut, bob, "👍"), http.StatusOK, &jsrv1.ReactionUpdated{})
	if !r1.Added || r1.Count != 1 || r1.UserId != bob || r1.Emoji != "👍" || r1.MessageId != msg.Id {
		t.Fatalf("first toggle = %v", r1)
	}
	if !e.drainWake() {
		t.Fatal("reaction did not wake the relay")
	}
	r2 := decode(t, toggle(http.MethodPost, alice, "👍"), http.StatusOK, &jsrv1.ReactionUpdated{})
	if !r2.Added || r2.Count != 2 {
		t.Fatalf("second toggle = %v", r2)
	}
	r3 := decode(t, toggle(http.MethodPut, bob, "👍"), http.StatusOK, &jsrv1.ReactionUpdated{})
	if r3.Added || r3.Count != 1 {
		t.Fatalf("toggle off = %v", r3)
	}

	events := e.store.outboxEvents()[1:]
	if len(events) != 3 {
		t.Fatalf("reaction events = %d, want 3", len(events))
	}
	for i, want := range []*jsrv1.ReactionUpdated{r1, r2, r3} {
		got := frame(t, events[i]).GetReactionUpdated()
		if !proto.Equal(got, want) || events[i].Subject != natsub.ChannelMsg(chText) {
			t.Fatalf("event %d = %v, want %v", i, got, want)
		}
	}

	hist := decode(t, e.do(http.MethodGet, fmt.Sprintf("/v1/channels/%d/history", chText), alice, nil), http.StatusOK, &jsrv1.HistoryResponse{})
	rc := hist.Messages[0].Reactions
	if len(rc) != 1 || rc[0].Emoji != "👍" || rc[0].Count != 1 || !rc[0].ReactedByMe {
		t.Fatalf("alice's view of reactions = %v", rc)
	}

	for _, bad := range []string{"", "a b", "x\n", strings.Repeat("😀", 17)} {
		expectError(t, toggle(http.MethodPut, bob, bad), http.StatusBadRequest, CodeInvalidArgument)
	}
	expectError(t, toggle(http.MethodPut, outsider, "👍"), http.StatusNotFound, CodeNotFound)
	expectError(t, toggle(http.MethodPut, muted, "👍"), http.StatusForbidden, CodeMuted)
	expectError(t, e.do(http.MethodPut, path, bob, &jsrv1.ToggleReactionRequest{ChannelId: chText, MessageId: msg.Id + 1, Emoji: "👍"}), http.StatusBadRequest, CodeInvalidArgument)
}

func TestReactionDistinctEmojiCap(t *testing.T) {
	e := newEnv(t)
	msg := e.mustSend(alice, chText, "x")
	path := fmt.Sprintf("/v1/messages/%d/reactions", msg.Id)
	// A full set of hidden emojis must leave every visible slot available.
	for i := range MaxReactionEmojis {
		decode(t, e.do(http.MethodPut, path, shadow, &jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: fmt.Sprintf("hidden%d", i)}), http.StatusOK, &jsrv1.ReactionUpdated{})
	}
	expectError(t, e.do(http.MethodPut, path, shadow, &jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: "extra"}), http.StatusBadRequest, CodeInvalidArgument)
	for i := range MaxReactionEmojis {
		decode(t, e.do(http.MethodPut, path, bob, &jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: fmt.Sprintf("e%d", i)}), http.StatusOK, &jsrv1.ReactionUpdated{})
	}
	expectError(t, e.do(http.MethodPut, path, bob, &jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: "one-too-many"}), http.StatusBadRequest, CodeInvalidArgument)
	// A hidden-only emoji cannot bypass a full visible cap.
	expectError(t, e.do(http.MethodPut, path, alice, &jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: "hidden0"}), http.StatusBadRequest, CodeInvalidArgument)
	// Joining an existing emoji is still allowed.
	decode(t, e.do(http.MethodPut, path, alice, &jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: "e0"}), http.StatusOK, &jsrv1.ReactionUpdated{})
}

func TestReactionOnDeletedMessage(t *testing.T) {
	e := newEnv(t)
	msg := e.mustSend(alice, chText, "x")
	e.do(http.MethodDelete, fmt.Sprintf("/v1/messages/%d?channel_id=%d", msg.Id, chText), alice, nil)
	expectError(t, e.do(http.MethodPut, fmt.Sprintf("/v1/messages/%d/reactions", msg.Id), bob,
		&jsrv1.ToggleReactionRequest{ChannelId: chText, Emoji: "👍"}), http.StatusNotFound, CodeNotFound)
}

// ---------------------------------------------------------------------------
// Read state

func TestAckReadResetsMentions(t *testing.T) {
	e := newEnv(t)
	msg := decodeMessage(t, e.send(alice, &jsrv1.SendMessageRequest{ChannelId: chText, ClientNonce: uuid.NewString(), Body: "@bob", Mentions: []int64{bob}}), http.StatusCreated)
	if rs := e.store.readState(bob, chText); rs.MentionCount != 1 {
		t.Fatalf("mention_count = %d before ack", rs.MentionCount)
	}

	path := fmt.Sprintf("/v1/channels/%d/read", chText)
	if rec := e.do(http.MethodPost, path, bob, &jsrv1.AckReadRequest{ChannelId: chText, LastReadId: msg.Id}); rec.Code != http.StatusNoContent {
		t.Fatalf("ack status = %d: %s", rec.Code, rec.Body.String())
	}
	if rs := e.store.readState(bob, chText); rs.LastReadID != msg.Id || rs.MentionCount != 0 {
		t.Fatalf("read state = %+v, want last_read_id %d and mention_count 0", rs, msg.Id)
	}

	// Positions never move backwards or past the newest message.
	e.do(http.MethodPost, path, bob, &jsrv1.AckReadRequest{LastReadId: 1})
	e.do(http.MethodPost, path, bob, &jsrv1.AckReadRequest{LastReadId: 1 << 62})
	if rs := e.store.readState(bob, chText); rs.LastReadID != msg.Id {
		t.Fatalf("last_read_id = %d, want %d", rs.LastReadID, msg.Id)
	}

	expectError(t, e.do(http.MethodPost, path, bob, &jsrv1.AckReadRequest{ChannelId: chSlow, LastReadId: 1}), http.StatusBadRequest, CodeInvalidArgument)
	expectError(t, e.do(http.MethodPost, path, bob, &jsrv1.AckReadRequest{LastReadId: -1}), http.StatusBadRequest, CodeInvalidArgument)
	expectError(t, e.do(http.MethodPost, path, outsider, &jsrv1.AckReadRequest{LastReadId: 1}), http.StatusNotFound, CodeNotFound)
}

// ---------------------------------------------------------------------------
// History

func TestHistoryPagination(t *testing.T) {
	e := newEnv(t)
	var ids []int64
	for i := range 120 {
		ids = append(ids, e.mustSend(alice, chText, strconv.Itoa(i)).Id)
	}
	e.mustSend(alice, chSlow, "other channel")

	get := func(query string) *jsrv1.HistoryResponse {
		t.Helper()
		return decode(t, e.do(http.MethodGet, fmt.Sprintf("/v1/channels/%d/history%s", chText, query), bob, nil), http.StatusOK, &jsrv1.HistoryResponse{})
	}
	checkPage := func(page *jsrv1.HistoryResponse, want []int64, hasMore bool) {
		t.Helper()
		if page.HasMore != hasMore || len(page.Messages) != len(want) {
			t.Fatalf("page: %d messages, has_more=%v; want %d, %v", len(page.Messages), page.HasMore, len(want), hasMore)
		}
		for i, m := range page.Messages {
			if m.Id != want[i] {
				t.Fatalf("message %d id = %d, want %d (ascending)", i, m.Id, want[i])
			}
		}
	}

	p1 := get("")
	checkPage(p1, ids[70:], true) // default limit 50, newest page
	p2 := get(fmt.Sprintf("?before=%d", p1.Messages[0].Id))
	checkPage(p2, ids[20:70], true)
	p3 := get(fmt.Sprintf("?before=%d&limit=50", p2.Messages[0].Id))
	checkPage(p3, ids[:20], false)
	checkPage(get("?limit=500"), ids[20:], true) // capped at 100
	checkPage(get("?limit=120"), ids[20:], true)
	checkPage(get("?limit=3"), ids[117:], true)

	for _, q := range []string{"?limit=0", "?limit=-1", "?limit=x", "?before=0", "?before=-5", "?before=abc"} {
		expectError(t, e.do(http.MethodGet, fmt.Sprintf("/v1/channels/%d/history%s", chText, q), bob, nil), http.StatusBadRequest, CodeInvalidArgument)
	}
	expectError(t, e.do(http.MethodGet, fmt.Sprintf("/v1/channels/%d/history", chText), outsider, nil), http.StatusNotFound, CodeNotFound)
	expectError(t, e.do(http.MethodGet, "/v1/channels/999/history", bob, nil), http.StatusNotFound, CodeNotFound)
	expectError(t, e.do(http.MethodGet, "/v1/channels/abc/history", bob, nil), http.StatusBadRequest, CodeInvalidArgument)
}

// ---------------------------------------------------------------------------
// Slowmode backends

type failingSlowmode struct{ calls int }

func (f *failingSlowmode) Acquire(context.Context, int64, int64, time.Duration) (SlowmodeRelease, time.Duration, error) {
	f.calls++
	return nil, 0, errors.New("valkey: connection refused")
}

func TestFallbackSlowmodeUsesMemoryWhenValkeyFails(t *testing.T) {
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	primary := &failingSlowmode{}
	sm := &FallbackSlowmode{Primary: primary, Fallback: NewMemorySlowmode(func() time.Time { return now }), Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx := context.Background()

	release, _, err := sm.Acquire(ctx, 1, 2, 5*time.Second)
	if err != nil || release == nil {
		t.Fatalf("first acquire = %v, %v", release != nil, err)
	}
	blocked, retry, err := sm.Acquire(ctx, 1, 2, 5*time.Second)
	if err != nil || blocked != nil || retry != 5*time.Second {
		t.Fatalf("second acquire = %v, %v, %v; want cooldown from the fallback", blocked != nil, retry, err)
	}
	if primary.calls != 2 {
		t.Fatalf("primary tried %d times, want every call", primary.calls)
	}
	if err := release(ctx); err != nil {
		t.Fatal(err)
	}
	if release, _, _ := sm.Acquire(ctx, 1, 2, 5*time.Second); release == nil {
		t.Fatal("fallback slot was not released")
	}
}

func TestMemorySlowmodeExpiresAndSweeps(t *testing.T) {
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	sm := NewMemorySlowmode(func() time.Time { return now })
	ctx := context.Background()
	if release, _, _ := sm.Acquire(ctx, 1, 1, time.Second); release == nil {
		t.Fatal("first acquire refused")
	}
	if release, retry, _ := sm.Acquire(ctx, 1, 1, time.Second); release != nil || retry != time.Second {
		t.Fatalf("cooldown not enforced: acquired=%v retry=%v", release != nil, retry)
	}
	now = now.Add(2 * time.Minute)
	if release, _, _ := sm.Acquire(ctx, 1, 2, time.Second); release == nil {
		t.Fatal("acquire for another user refused")
	}
	if _, stale := sm.slots[SlowmodeKey(1, 1)]; stale {
		t.Fatal("expired entry was not swept")
	}
}

func TestSlowmodeLateReleasePreservesNewCooldown(t *testing.T) {
	now := time.Now()
	sm := NewMemorySlowmode(func() time.Time { return now })
	ctx := t.Context()
	first, _, err := sm.Acquire(ctx, 1, 2, time.Second)
	if err != nil || first == nil {
		t.Fatalf("first acquire failed: %v", err)
	}
	now = now.Add(time.Second)
	second, _, err := sm.Acquire(ctx, 1, 2, time.Minute)
	if err != nil || second == nil {
		t.Fatalf("reacquire failed: %v", err)
	}
	if err := first(ctx); err != nil {
		t.Fatal(err)
	}
	if release, retry, err := sm.Acquire(ctx, 1, 2, time.Minute); err != nil || release != nil || retry != time.Minute {
		t.Fatalf("late release changed newer cooldown: acquired=%v retry=%v err=%v", release != nil, retry, err)
	}
	if err := second(ctx); err != nil {
		t.Fatal(err)
	}
	if release, _, err := sm.Acquire(ctx, 1, 2, time.Minute); err != nil || release == nil {
		t.Fatalf("owner failed to release cooldown: %v", err)
	}
}

func TestSlowmodeKey(t *testing.T) {
	if got := SlowmodeKey(105, 7); got != "sm:105:7" {
		t.Fatalf("SlowmodeKey = %q", got)
	}
}

// ---------------------------------------------------------------------------
// Construction

func TestNewRequiresDependencies(t *testing.T) {
	if _, err := New(Config{IDs: &snowflake.Generator{}}); err == nil {
		t.Fatal("New without Store succeeded")
	}
	if _, err := New(Config{Store: newFakeStore(time.Now)}); err == nil {
		t.Fatal("New without IDs succeeded")
	}
}

func TestRegisterRoutesRequiresAuth(t *testing.T) {
	h, err := New(Config{Store: newFakeStore(time.Now), IDs: &snowflake.Generator{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("RegisterRoutes without auth middleware did not panic")
		}
	}()
	h.RegisterRoutes(http.NewServeMux(), nil, func(context.Context) (int64, bool) { return 0, false })
}

func TestAttachmentJSONUsesProtoFieldNames(t *testing.T) {
	b, err := encodeAttachments([]Attachment{{ObjectKey: "k", ContentType: "image/webp", Width: 1, Height: 2, SizeBytes: 3, Blurhash: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"object_key":"k","content_type":"image/webp","width":1,"height":2,"size_bytes":3,"blurhash":"b"}]`
	if string(b) != want {
		t.Fatalf("attachments JSON = %s, want %s", b, want)
	}
	if b, _ := encodeAttachments(nil); b != nil {
		t.Fatal("empty attachments should be SQL NULL")
	}
}

func TestSlowmodeFailOpen(t *testing.T) {
	primary := &failingSlowmode{}
	sm := FallbackSlowmode{Primary: primary, FailOpen: true}
	for range 2 {
		release, retry, err := sm.Acquire(t.Context(), 1, 2, time.Minute)
		if err != nil || retry != 0 || release == nil || release(t.Context()) != nil {
			t.Fatal("expected admission with a safe release during outage")
		}
	}
	if primary.calls != 2 {
		t.Fatal("must retry Valkey on every acquisition")
	}
}
