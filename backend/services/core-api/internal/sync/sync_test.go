package sync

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
	gosync "sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/klauspost/compress/zstd"
	"google.golang.org/protobuf/proto"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
)

var _ DB = (*pgxpool.Pool)(nil)

// ---------------------------------------------------------------------------
// Fakes

type fakeStore struct {
	mu gosync.Mutex

	readable  map[int64]map[int64]bool   // userID -> channelID set
	messages  map[int64][]*jsrv1.Message // channelID -> ascending messages
	bootstrap *jsrv1.BootstrapResponse
	bootErr   error

	readableCalls [][]int64
	afterCalls    [][]Cursor
	afterLimits   []int
}

func newFakeStore() *fakeStore {
	return &fakeStore{readable: map[int64]map[int64]bool{}, messages: map[int64][]*jsrv1.Message{}}
}

func (f *fakeStore) grant(user int64, channels ...int64) {
	if f.readable[user] == nil {
		f.readable[user] = map[int64]bool{}
	}
	for _, c := range channels {
		f.readable[user][c] = true
	}
}

// fill gives channel n messages with IDs base+1 ... base+n.
func (f *fakeStore) fill(channel int64, base int64, n int) {
	for i := 1; i <= n; i++ {
		f.messages[channel] = append(f.messages[channel], &jsrv1.Message{
			Id: base + int64(i), ChannelId: channel, AuthorId: 1, Body: "msg " + strconv.Itoa(i),
		})
	}
}

func (f *fakeStore) Bootstrap(context.Context, int64) (*jsrv1.BootstrapResponse, error) {
	if f.bootErr != nil {
		return nil, f.bootErr
	}
	return proto.Clone(f.bootstrap).(*jsrv1.BootstrapResponse), nil
}

func (f *fakeStore) ReadableChannels(_ context.Context, userID int64, ids []int64) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readableCalls = append(f.readableCalls, ids)
	var out []int64
	for _, id := range ids {
		if f.readable[userID][id] {
			out = append(out, id)
		}
	}
	return out, nil
}

func (f *fakeStore) MessagesAfter(_ context.Context, _ int64, cursors []Cursor, limit int) (map[int64][]*jsrv1.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.afterCalls = append(f.afterCalls, cursors)
	f.afterLimits = append(f.afterLimits, limit)
	out := map[int64][]*jsrv1.Message{}
	for _, c := range cursors {
		for _, m := range f.messages[c.ChannelID] {
			if m.GetId() > c.LastSeenID && len(out[c.ChannelID]) < limit {
				out[c.ChannelID] = append(out[c.ChannelID], m)
			}
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Harness

type userKey struct{}

const testUserHeader = "X-Test-User"

var fixedNow = time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

func testAuthMw(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Get(testUserHeader); v != "" {
			id, _ := strconv.ParseInt(v, 10, 64)
			r = r.WithContext(context.WithValue(r.Context(), userKey{}, id))
		}
		next.ServeHTTP(w, r)
	})
}

func testUserFromCtx(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(userKey{}).(int64)
	return id, ok
}

func newMux(store Store) *http.ServeMux {
	svc := NewService(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	svc.now = func() time.Time { return fixedNow }
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux, testAuthMw, testUserFromCtx)
	return mux
}

func do(t *testing.T, h http.Handler, method, path string, user int64, body proto.Message, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := proto.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", httpx.ContentTypeProto)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	if user != 0 {
		req.Header.Set(testUserHeader, strconv.FormatInt(user, 10))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func syncReq(cursors ...int64) *jsrv1.SyncRequest {
	req := &jsrv1.SyncRequest{}
	for i := 0; i+1 < len(cursors); i += 2 {
		req.Cursors = append(req.Cursors, &jsrv1.SyncChannelCursor{ChannelId: cursors[i], LastSeenId: cursors[i+1]})
	}
	return req
}

func decodeSync(t *testing.T, rec *httptest.ResponseRecorder) *jsrv1.SyncResponse {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var resp jsrv1.SyncResponse
	if err := proto.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return &resp
}

// ---------------------------------------------------------------------------
// Sync

func TestSyncRejectsNonMemberChannel(t *testing.T) {
	store := newFakeStore()
	store.grant(7, 101, 102)
	store.fill(101, 0, 3)
	store.fill(201, 0, 3) // another community's channel
	mux := newMux(store)

	for name, req := range map[string]*jsrv1.SyncRequest{
		"only foreign":     syncReq(201, 0),
		"mixed with owned": syncReq(101, 0, 201, 0),
		"unknown channel":  syncReq(101, 0, 999999, 0),
	} {
		rec := do(t, mux, http.MethodPost, "/v1/sync", 7, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", name, rec.Code)
		}
		if bytes.Contains(rec.Body.Bytes(), []byte("msg ")) {
			t.Errorf("%s: forbidden response leaked messages", name)
		}
	}
	if len(store.afterCalls) != 0 {
		t.Fatalf("messages were read for a forbidden request: %v", store.afterCalls)
	}

	// The same channels are readable by a user who is a member.
	store.grant(8, 201)
	resp := decodeSync(t, do(t, mux, http.MethodPost, "/v1/sync", 8, syncReq(201, 0)))
	if len(resp.GetChannels()) != 1 || len(resp.GetChannels()[0].GetMessages()) != 3 {
		t.Fatalf("member sync %v", resp)
	}
}

func TestSyncCapsAt100WithHasMore(t *testing.T) {
	store := newFakeStore()
	store.grant(7, 101, 102, 103)
	store.fill(101, 1000, 250)
	store.fill(102, 5000, PageSize) // exactly one page
	store.fill(103, 9000, 5)
	mux := newMux(store)

	resp := decodeSync(t, do(t, mux, http.MethodPost, "/v1/sync", 7, syncReq(101, 0, 102, 0, 103, 9005)))
	if got := store.afterLimits[0]; got != PageSize+1 {
		t.Fatalf("store limit %d, want %d (one extra row detects has_more)", got, PageSize+1)
	}
	if resp.GetServerTimeMs() != fixedNow.UnixMilli() {
		t.Fatalf("server_time_ms %d", resp.GetServerTimeMs())
	}
	if len(resp.GetChannels()) != 3 {
		t.Fatalf("channels %d", len(resp.GetChannels()))
	}
	assertPage(t, resp.GetChannels()[0], 101, 1001, PageSize, true)
	assertPage(t, resp.GetChannels()[1], 102, 5001, PageSize, false)
	assertPage(t, resp.GetChannels()[2], 103, 0, 0, false)

	// Resume from the last ID of each page until the channel drains.
	cursor, pages := int64(0), 0
	for {
		page := decodeSync(t, do(t, mux, http.MethodPost, "/v1/sync", 7, syncReq(101, cursor))).GetChannels()[0]
		pages++
		msgs := page.GetMessages()
		if len(msgs) > PageSize {
			t.Fatalf("page %d has %d messages", pages, len(msgs))
		}
		if len(msgs) > 0 {
			if msgs[0].GetId() != cursor+1 && cursor != 0 {
				t.Fatalf("page %d starts at %d after cursor %d", pages, msgs[0].GetId(), cursor)
			}
			cursor = msgs[len(msgs)-1].GetId()
		}
		if !page.GetHasMore() {
			break
		}
	}
	if pages != 3 || cursor != 1250 {
		t.Fatalf("drained in %d pages ending at %d, want 3 pages ending at 1250", pages, cursor)
	}
}

func assertPage(t *testing.T, page *jsrv1.SyncChannelMessages, channel, firstID int64, n int, hasMore bool) {
	t.Helper()
	if page.GetChannelId() != channel || len(page.GetMessages()) != n || page.GetHasMore() != hasMore {
		t.Fatalf("channel %d: got id=%d n=%d has_more=%v, want n=%d has_more=%v",
			channel, page.GetChannelId(), len(page.GetMessages()), page.GetHasMore(), n, hasMore)
	}
	for i, m := range page.GetMessages() {
		if m.GetId() != firstID+int64(i) {
			t.Fatalf("channel %d message %d id %d, want ascending from %d", channel, i, m.GetId(), firstID)
		}
	}
}

func TestSyncValidation(t *testing.T) {
	store := newFakeStore()
	store.grant(7, 101)
	mux := newMux(store)

	tooMany := &jsrv1.SyncRequest{}
	for i := range MaxCursors + 1 {
		tooMany.Cursors = append(tooMany.Cursors, &jsrv1.SyncChannelCursor{ChannelId: int64(i + 1)})
	}
	for name, req := range map[string]*jsrv1.SyncRequest{
		"too many":      tooMany,
		"zero channel":  syncReq(0, 0),
		"negative seen": syncReq(101, -1),
	} {
		if rec := do(t, mux, http.MethodPost, "/v1/sync", 7, req); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/sync", bytes.NewReader([]byte{0xff, 0xff}))
	req.Header.Set(testUserHeader, "7")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("malformed body: status %d", rec.Code)
	}
	if len(store.readableCalls) != 0 {
		t.Fatal("invalid request reached the store")
	}
}

func TestSyncMergesDuplicateCursors(t *testing.T) {
	store := newFakeStore()
	store.grant(7, 101)
	store.fill(101, 0, 10)
	mux := newMux(store)
	resp := decodeSync(t, do(t, mux, http.MethodPost, "/v1/sync", 7, syncReq(101, 8, 101, 3)))
	if len(resp.GetChannels()) != 1 {
		t.Fatalf("channels %d, want duplicates merged", len(resp.GetChannels()))
	}
	assertPage(t, resp.GetChannels()[0], 101, 4, 7, false)
	if got := store.afterCalls[0]; len(got) != 1 || got[0] != (Cursor{101, 3}) {
		t.Fatalf("store cursors %v", got)
	}
}

func TestSyncEmptyRequest(t *testing.T) {
	store := newFakeStore()
	resp := decodeSync(t, do(t, newMux(store), http.MethodPost, "/v1/sync", 7, &jsrv1.SyncRequest{}))
	if len(resp.GetChannels()) != 0 || resp.GetServerTimeMs() != fixedNow.UnixMilli() {
		t.Fatalf("response %v", resp)
	}
	if len(store.readableCalls)+len(store.afterCalls) != 0 {
		t.Fatal("empty request hit the store")
	}
}

// ---------------------------------------------------------------------------
// Bootstrap and encoding

func bigBootstrap() *jsrv1.BootstrapResponse {
	resp := &jsrv1.BootstrapResponse{
		User: &jsrv1.UserProfile{Id: 7, Handle: "dev", DisplayName: "Steel City Dev", Email: "dev@example.com"},
	}
	for c := int64(1); c <= 3; c++ {
		resp.Communities = append(resp.Communities, &jsrv1.Community{
			Id: c * 10, Slug: fmt.Sprintf("community-%d", c), Name: "Community", MemberCount: 12, InviteCode: "JSRTECH",
		})
		for ch := int64(1); ch <= 8; ch++ {
			resp.Channels = append(resp.Channels, &jsrv1.Channel{
				Id: c*100 + ch, CommunityId: c * 10, Name: "general", Topic: "Ask tech questions and meet other locals.",
				Kind: jsrv1.ChannelKind_CHANNEL_KIND_TEXT, LastMessageId: 5000 + ch, LastReadId: 4990, UnreadCount: 10, MentionCount: 1,
			})
		}
	}
	return resp
}

func TestBootstrapZstdProtobuf(t *testing.T) {
	store := newFakeStore()
	store.bootstrap = bigBootstrap()
	mux := newMux(store)

	rec := do(t, mux, http.MethodGet, "/v1/bootstrap", 7, nil, "Accept-Encoding", "gzip, zstd")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if ce := rec.Header().Get("Content-Encoding"); ce != "zstd" {
		t.Fatalf("Content-Encoding %q, want zstd", ce)
	}
	if ct := rec.Header().Get("Content-Type"); ct != httpx.ContentTypeProto {
		t.Fatalf("Content-Type %q", ct)
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte{0x28, 0xb5, 0x2f, 0xfd}) {
		t.Fatal("body is not a zstd frame")
	}
	dec, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	raw, err := dec.DecodeAll(rec.Body.Bytes(), nil)
	if err != nil {
		t.Fatalf("zstd decode: %v", err)
	}
	if len(raw) <= rec.Body.Len() {
		t.Fatalf("compressed %d bytes >= raw %d bytes", rec.Body.Len(), len(raw))
	}
	var got jsrv1.BootstrapResponse
	if err := proto.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := bigBootstrap()
	want.ServerTimeMs = fixedNow.UnixMilli()
	if !proto.Equal(&got, want) {
		t.Fatal("decoded bootstrap differs from store snapshot")
	}

	// Without zstd in Accept-Encoding the same payload is plain protobuf.
	rec = do(t, mux, http.MethodGet, "/v1/bootstrap", 7, nil)
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("unexpected Content-Encoding %q", rec.Header().Get("Content-Encoding"))
	}
	got.Reset()
	if err := proto.Unmarshal(rec.Body.Bytes(), &got); err != nil || !proto.Equal(&got, want) {
		t.Fatalf("plain bootstrap mismatch (err %v)", err)
	}
}

func TestSyncZstdProtobuf(t *testing.T) {
	store := newFakeStore()
	store.grant(7, 101)
	store.fill(101, 0, 50)
	rec := do(t, newMux(store), http.MethodPost, "/v1/sync", 7, syncReq(101, 0), "Accept-Encoding", "zstd")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "zstd" {
		t.Fatalf("status %d encoding %q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
	dec, _ := zstd.NewReader(nil)
	defer dec.Close()
	raw, err := dec.DecodeAll(rec.Body.Bytes(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var resp jsrv1.SyncResponse
	if err := proto.Unmarshal(raw, &resp); err != nil || len(resp.GetChannels()[0].GetMessages()) != 50 {
		t.Fatalf("sync decode err=%v resp=%v", err, &resp)
	}
}

func TestBootstrapErrors(t *testing.T) {
	store := newFakeStore()
	store.bootErr = ErrUserNotFound
	mux := newMux(store)
	if rec := do(t, mux, http.MethodGet, "/v1/bootstrap", 7, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing user: status %d", rec.Code)
	}
	store.bootErr = errors.New("db down")
	rec := do(t, mux, http.MethodGet, "/v1/bootstrap", 7, nil)
	if rec.Code != http.StatusInternalServerError || bytes.Contains(rec.Body.Bytes(), []byte("db down")) {
		t.Fatalf("db error: status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestRoutesRequireAuth(t *testing.T) {
	store := newFakeStore()
	store.bootstrap = bigBootstrap()
	mux := newMux(store)
	if rec := do(t, mux, http.MethodGet, "/v1/bootstrap", 0, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bootstrap: status %d", rec.Code)
	}
	if rec := do(t, mux, http.MethodPost, "/v1/sync", 0, syncReq(101, 0)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("sync: status %d", rec.Code)
	}
	if len(store.readableCalls) != 0 {
		t.Fatal("unauthenticated sync reached the store")
	}
}

func TestDecodeAttachments(t *testing.T) {
	raw := []byte(`[
		{"object_key": "u/7/a.webp", "content_type": "image/webp", "width": 640, "height": 480, "size_bytes": "2048"},
		{"objectKey": "u/7/b.webp", "sizeBytes": 10, "blurhash": "LEHV6n", "extra": true},
		"not an object"
	]`)
	got := decodeAttachments(raw)
	if len(got) != 2 {
		t.Fatalf("attachments %v", got)
	}
	if got[0].GetObjectKey() != "u/7/a.webp" || got[0].GetWidth() != 640 || got[0].GetSizeBytes() != 2048 {
		t.Fatalf("first %v", got[0])
	}
	if got[1].GetObjectKey() != "u/7/b.webp" || got[1].GetSizeBytes() != 10 || got[1].GetBlurhash() != "LEHV6n" {
		t.Fatalf("second %v", got[1])
	}
	if decodeAttachments(nil) != nil || decodeAttachments([]byte(`{"oops":1}`)) != nil {
		t.Fatal("nil or malformed attachments must decode to nil")
	}
}
