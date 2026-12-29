package communities

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"google.golang.org/protobuf/proto"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
)

var _ DB = (*pgxpool.Pool)(nil)

// ---------------------------------------------------------------------------
// Fakes

type fakeStore struct {
	mu sync.Mutex

	roles map[[2]int64]uint64 // {communityID, userID} -> role bits

	discoverCalls  []DiscoverFilter
	discoverResult []*jsrv1.Community

	created       []NewCommunity
	createErrs    []error // consumed one per CreateCommunity call
	joins         []JoinTarget
	joinRoleBits  []uint64
	joinErr       error
	channels      []NewChannel
	membersCalls  int
	membersResult []*jsrv1.CommunityMember
}

func newFakeStore() *fakeStore {
	return &fakeStore{roles: make(map[[2]int64]uint64)}
}

func (f *fakeStore) Discover(_ context.Context, filter DiscoverFilter) ([]*jsrv1.Community, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.discoverCalls = append(f.discoverCalls, filter)
	return f.discoverResult, nil
}

func (f *fakeStore) CreateCommunity(_ context.Context, c NewCommunity) (*jsrv1.Community, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, c)
	if len(f.createErrs) > 0 {
		err := f.createErrs[0]
		f.createErrs = f.createErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	f.roles[[2]int64{c.ID, c.OwnerID}] = c.OwnerRoleBits
	return &jsrv1.Community{Id: c.ID, Slug: c.Slug, Name: c.Name, OwnerId: c.OwnerID,
		InviteCode: c.InviteCode, IsPublic: c.IsPublic, MemberCount: 1}, nil
}

func (f *fakeStore) Join(_ context.Context, t JoinTarget, userID int64, roleBits uint64) (*jsrv1.Community, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.joins = append(f.joins, t)
	f.joinRoleBits = append(f.joinRoleBits, roleBits)
	if f.joinErr != nil {
		return nil, f.joinErr
	}
	return &jsrv1.Community{Id: 10, Slug: "jamshedpur-tech", MemberCount: 2}, nil
}

// role returns the caller's role bits, mirroring PGStore's membership check.
func (f *fakeStore) role(communityID, userID int64) (uint64, error) {
	bits, ok := f.roles[[2]int64{communityID, userID}]
	if !ok {
		return 0, ErrNotMember
	}
	return bits, nil
}

func (f *fakeStore) CreateChannel(_ context.Context, actorID int64, c NewChannel) (*jsrv1.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bits, err := f.role(c.CommunityID, actorID)
	if err != nil {
		return nil, err
	}
	if !CanManageChannels(bits) {
		return nil, ErrForbidden
	}
	f.channels = append(f.channels, c)
	return &jsrv1.Channel{Id: c.ID, CommunityId: c.CommunityID, Name: c.Name, Topic: c.Topic,
		Kind: KindToProto(c.Kind), SlowmodeSec: uint32(c.SlowmodeSec), Position: uint32(c.Position)}, nil
}

// Members counts only authorized listings in membersCalls.
func (f *fakeStore) Members(_ context.Context, actorID, communityID int64, _ int) ([]*jsrv1.CommunityMember, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bits, err := f.role(communityID, actorID)
	if err != nil {
		return nil, err
	}
	if !rbac.Has(bits, rbac.PermRead) {
		return nil, ErrForbidden
	}
	f.membersCalls++
	out := make([]*jsrv1.CommunityMember, len(f.membersResult))
	for i, m := range f.membersResult {
		out[i] = proto.Clone(m).(*jsrv1.CommunityMember)
	}
	return out, nil
}

type seqIDs struct {
	mu   sync.Mutex
	next int64
}

func (s *seqIDs) Next() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	return 1000 + s.next, nil
}

type fakePresence struct {
	online map[int64]bool
	err    error
	asked  []int64
}

func (p *fakePresence) Online(_ context.Context, ids []int64) ([]bool, error) {
	p.asked = append(p.asked, ids...)
	if p.err != nil {
		return nil, p.err
	}
	out := make([]bool, len(ids))
	for i, id := range ids {
		out[i] = p.online[id]
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Harness

type userKey struct{}

const testUserHeader = "X-Test-User"

// testAuthMw mimics the real auth middleware: it stores the caller from a
// test header in the context.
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

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newMux(store Store, presence Presence) (*http.ServeMux, *Service) {
	svc := NewService(store, &seqIDs{}, presence, quietLogger())
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux, testAuthMw, testUserFromCtx)
	return mux, svc
}

func do(t *testing.T, h http.Handler, method, path string, user int64, body proto.Message) *httptest.ResponseRecorder {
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
	if user != 0 {
		req.Header.Set(testUserHeader, strconv.FormatInt(user, 10))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder, msg proto.Message) {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != httpx.ContentTypeProto {
		t.Fatalf("content-type %q, body %s", ct, rec.Body.String())
	}
	if err := proto.Unmarshal(rec.Body.Bytes(), msg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Tests

func TestKindFromProto(t *testing.T) {
	tests := []struct {
		in      jsrv1.ChannelKind
		want    int16
		wantErr bool
	}{
		{jsrv1.ChannelKind_CHANNEL_KIND_TEXT, 0, false},
		{jsrv1.ChannelKind_CHANNEL_KIND_ANNOUNCEMENT, 1, false},
		{jsrv1.ChannelKind_CHANNEL_KIND_VOICE, 2, false},
		{jsrv1.ChannelKind_CHANNEL_KIND_UNSPECIFIED, 0, true},
		{jsrv1.ChannelKind(42), 0, true},
		{jsrv1.ChannelKind(-1), 0, true},
	}
	for _, tt := range tests {
		got, err := KindFromProto(tt.in)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("KindFromProto(%v) = %d, %v; want %d, err=%v", tt.in, got, err, tt.want, tt.wantErr)
		}
		if err != nil && !errors.Is(err, ErrInvalidChannelKind) {
			t.Errorf("KindFromProto(%v) error %v is not ErrInvalidChannelKind", tt.in, err)
		}
	}
}

func TestKindToProto(t *testing.T) {
	tests := map[int16]jsrv1.ChannelKind{
		0:  jsrv1.ChannelKind_CHANNEL_KIND_TEXT,
		1:  jsrv1.ChannelKind_CHANNEL_KIND_ANNOUNCEMENT,
		2:  jsrv1.ChannelKind_CHANNEL_KIND_VOICE,
		3:  jsrv1.ChannelKind_CHANNEL_KIND_UNSPECIFIED,
		-1: jsrv1.ChannelKind_CHANNEL_KIND_UNSPECIFIED,
	}
	for in, want := range tests {
		if got := KindToProto(in); got != want {
			t.Errorf("KindToProto(%d) = %v, want %v", in, got, want)
		}
	}
	// Every valid proto kind round-trips through SQL.
	for _, k := range []jsrv1.ChannelKind{1, 2, 3} {
		sql, err := KindFromProto(k)
		if err != nil || KindToProto(sql) != k {
			t.Errorf("round trip %v -> %d -> %v (err %v)", k, sql, KindToProto(sql), err)
		}
	}
}

func TestCreateChannelRBAC(t *testing.T) {
	const community, user = int64(10), int64(7)
	tests := []struct {
		name   string
		bits   *uint64
		status int
	}{
		{"non-member", nil, http.StatusForbidden},
		{"member", ptr(rbac.RoleMember), http.StatusForbidden},
		{"moderator", ptr(rbac.RoleModerator), http.StatusForbidden},
		{"manage-chans only", ptr(rbac.PermManageChans), http.StatusCreated},
		{"admin bit only", ptr(rbac.PermAdmin), http.StatusCreated},
		{"admin role", ptr(rbac.RoleAdmin), http.StatusCreated},
		{"owner", ptr(rbac.RoleOwner), http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newFakeStore()
			if tt.bits != nil {
				store.roles[[2]int64{community, user}] = *tt.bits
			}
			mux, _ := newMux(store, nil)
			rec := do(t, mux, http.MethodPost, "/v1/communities/10/channels", user,
				&jsrv1.CreateChannelRequest{Name: "tech-jobs", Kind: jsrv1.ChannelKind_CHANNEL_KIND_TEXT})
			if rec.Code != tt.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.status, rec.Body.String())
			}
			if tt.status != http.StatusCreated && len(store.channels) != 0 {
				t.Fatalf("forbidden request created a channel: %+v", store.channels)
			}
			if tt.status == http.StatusCreated && len(store.channels) != 1 {
				t.Fatalf("channels created: %d", len(store.channels))
			}
		})
	}
}

func TestCreateChannelKindMapping(t *testing.T) {
	tests := []struct {
		kind    jsrv1.ChannelKind
		status  int
		wantSQL int16
	}{
		{jsrv1.ChannelKind_CHANNEL_KIND_TEXT, http.StatusCreated, 0},
		{jsrv1.ChannelKind_CHANNEL_KIND_ANNOUNCEMENT, http.StatusCreated, 1},
		{jsrv1.ChannelKind_CHANNEL_KIND_VOICE, http.StatusCreated, 2},
		{jsrv1.ChannelKind_CHANNEL_KIND_UNSPECIFIED, http.StatusBadRequest, 0},
		{jsrv1.ChannelKind(9), http.StatusBadRequest, 0},
	}
	for _, tt := range tests {
		t.Run(tt.kind.String(), func(t *testing.T) {
			store := newFakeStore()
			store.roles[[2]int64{10, 7}] = rbac.RoleOwner
			mux, _ := newMux(store, nil)
			rec := do(t, mux, http.MethodPost, "/v1/communities/10/channels", 7,
				&jsrv1.CreateChannelRequest{CommunityId: 10, Name: "Town Hall", Topic: " news ", Kind: tt.kind, SlowmodeSec: 30, Position: 4})
			if rec.Code != tt.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.status, rec.Body.String())
			}
			if tt.status != http.StatusCreated {
				if len(store.channels) != 0 {
					t.Fatal("invalid kind reached the store")
				}
				return
			}
			got := store.channels[0]
			want := NewChannel{ID: got.ID, CommunityID: 10, Name: "town-hall", Topic: "news", Kind: tt.wantSQL, SlowmodeSec: 30, Position: 4}
			if got != want || got.ID <= 0 {
				t.Fatalf("store got %+v, want %+v", got, want)
			}
			var ch jsrv1.Channel
			decode(t, rec, &ch)
			if ch.GetKind() != tt.kind || ch.GetId() != got.ID || ch.GetName() != "town-hall" {
				t.Fatalf("response %v", &ch)
			}
		})
	}
}

func TestCreateChannelValidation(t *testing.T) {
	store := newFakeStore()
	store.roles[[2]int64{10, 7}] = rbac.RoleOwner
	mux, _ := newMux(store, nil)
	text := jsrv1.ChannelKind_CHANNEL_KIND_TEXT
	tests := []struct {
		name string
		path string
		req  *jsrv1.CreateChannelRequest
	}{
		{"path mismatch", "/v1/communities/10/channels", &jsrv1.CreateChannelRequest{CommunityId: 11, Name: "x", Kind: text}},
		{"bad path id", "/v1/communities/abc/channels", &jsrv1.CreateChannelRequest{Name: "x", Kind: text}},
		{"zero path id", "/v1/communities/0/channels", &jsrv1.CreateChannelRequest{Name: "x", Kind: text}},
		{"empty name", "/v1/communities/10/channels", &jsrv1.CreateChannelRequest{Name: "  ", Kind: text}},
		{"symbol name", "/v1/communities/10/channels", &jsrv1.CreateChannelRequest{Name: "a/b", Kind: text}},
		{"long name", "/v1/communities/10/channels", &jsrv1.CreateChannelRequest{Name: strings.Repeat("a", 33), Kind: text}},
		{"slowmode", "/v1/communities/10/channels", &jsrv1.CreateChannelRequest{Name: "x", Kind: text, SlowmodeSec: 21601}},
		{"position", "/v1/communities/10/channels", &jsrv1.CreateChannelRequest{Name: "x", Kind: text, Position: 1 << 15}},
	}
	for _, tt := range tests {
		if rec := do(t, mux, http.MethodPost, tt.path, 7, tt.req); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", tt.name, rec.Code)
		}
	}
	if len(store.channels) != 0 {
		t.Fatalf("invalid requests created channels: %+v", store.channels)
	}
}

func TestMembersRejectsNonMember(t *testing.T) {
	store := newFakeStore()
	store.roles[[2]int64{10, 7}] = rbac.RoleMember
	store.roles[[2]int64{10, 8}] = 0 // member whose read permission was revoked
	presence := &fakePresence{}
	mux, _ := newMux(store, presence)

	for _, tc := range []struct {
		user int64
		path string
	}{
		{99, "/v1/communities/10/members"}, // stranger
		{7, "/v1/communities/20/members"},  // member elsewhere only
		{8, "/v1/communities/10/members"},  // no PermRead
	} {
		if rec := do(t, mux, http.MethodGet, tc.path, tc.user, nil); rec.Code != http.StatusForbidden {
			t.Errorf("user %d %s: status %d, want 403", tc.user, tc.path, rec.Code)
		}
	}
	if store.membersCalls != 0 || len(presence.asked) != 0 {
		t.Fatalf("non-member reached the member list (store %d, presence %v)", store.membersCalls, presence.asked)
	}
}

func TestMembersOnlineStatus(t *testing.T) {
	store := newFakeStore()
	store.roles[[2]int64{10, 7}] = rbac.RoleMember
	store.membersResult = []*jsrv1.CommunityMember{
		{UserId: 1, Handle: "jsr_system", RoleBits: rbac.RoleOwner},
		{UserId: 7, Handle: "dev", RoleBits: rbac.RoleMember},
		{UserId: 9, Handle: "maker", RoleBits: rbac.RoleMember},
	}

	t.Run("live", func(t *testing.T) {
		presence := &fakePresence{online: map[int64]bool{7: true, 9: true}}
		mux, _ := newMux(store, presence)
		rec := do(t, mux, http.MethodGet, "/v1/communities/10/members", 7, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		var resp jsrv1.MembersResponse
		decode(t, rec, &resp)
		got := map[int64]bool{}
		for _, m := range resp.GetMembers() {
			got[m.GetUserId()] = m.GetOnline()
		}
		if len(got) != 3 || got[1] || !got[7] || !got[9] {
			t.Fatalf("online = %v", got)
		}
	})

	t.Run("presence down", func(t *testing.T) {
		mux, _ := newMux(store, &fakePresence{err: errors.New("valkey down")})
		rec := do(t, mux, http.MethodGet, "/v1/communities/10/members", 7, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d", rec.Code)
		}
		var resp jsrv1.MembersResponse
		decode(t, rec, &resp)
		for _, m := range resp.GetMembers() {
			if m.GetOnline() {
				t.Fatalf("member %d online while presence is down", m.GetUserId())
			}
		}
	})

	t.Run("no valkey", func(t *testing.T) {
		mux, _ := newMux(store, NewValkeyPresence(nil))
		rec := do(t, mux, http.MethodGet, "/v1/communities/10/members", 7, nil)
		var resp jsrv1.MembersResponse
		decode(t, rec, &resp)
		if len(resp.GetMembers()) != 3 {
			t.Fatalf("members %d", len(resp.GetMembers()))
		}
		for _, m := range resp.GetMembers() {
			if m.GetOnline() {
				t.Fatal("online without valkey")
			}
		}
	})
}

func TestCreateCommunity(t *testing.T) {
	store := newFakeStore()
	mux, _ := newMux(store, nil)
	rec := do(t, mux, http.MethodPost, "/v1/communities", 7, &jsrv1.CreateCommunityRequest{
		Slug: " Bistupur-Devs ", Name: " Bistupur Devs ", Description: "Coffee and code", Category: "Tech", IsPublic: true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if len(store.created) != 1 {
		t.Fatalf("created %d", len(store.created))
	}
	c := store.created[0]
	if c.Slug != "bistupur-devs" || c.Name != "Bistupur Devs" || c.OwnerID != 7 || c.OwnerRoleBits != rbac.RoleOwner {
		t.Fatalf("community %+v", c)
	}
	if c.ID <= 0 || c.DefaultChannel.ID <= 0 || c.ID == c.DefaultChannel.ID {
		t.Fatalf("ids community=%d channel=%d", c.ID, c.DefaultChannel.ID)
	}
	if c.DefaultChannel.Name != "general" || c.DefaultChannel.Kind != int16(rbac.ChannelKindText) {
		t.Fatalf("default channel %+v", c.DefaultChannel)
	}
	if !validInviteCode(c.InviteCode) {
		t.Fatalf("invite code %q", c.InviteCode)
	}
	var resp jsrv1.Community
	decode(t, rec, &resp)
	if resp.GetId() != c.ID || resp.GetInviteCode() != c.InviteCode || resp.GetMemberCount() != 1 {
		t.Fatalf("response %v", &resp)
	}
}

func TestCreateCommunityInviteCollisionRetries(t *testing.T) {
	store := newFakeStore()
	store.createErrs = []error{ErrInviteCodeTaken, ErrInviteCodeTaken, nil}
	mux, svc := newMux(store, nil)
	codes := []string{"AAAAAAAA", "BBBBBBBB", "CCCCCCCC"}
	svc.newInviteCode = func() string { c := codes[0]; codes = codes[1:]; return c }

	rec := do(t, mux, http.MethodPost, "/v1/communities", 7, &jsrv1.CreateCommunityRequest{Slug: "steel", Name: "Steel"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d", rec.Code)
	}
	if len(store.created) != 3 || store.created[2].InviteCode != "CCCCCCCC" {
		t.Fatalf("attempts %+v", store.created)
	}
	if store.created[0].ID != store.created[2].ID {
		t.Fatal("retry must reuse the community id")
	}

	// Persistent collisions give up instead of looping forever.
	store = newFakeStore()
	store.createErrs = []error{ErrInviteCodeTaken, ErrInviteCodeTaken, ErrInviteCodeTaken, ErrInviteCodeTaken, ErrInviteCodeTaken, nil}
	mux, _ = newMux(store, nil)
	rec = do(t, mux, http.MethodPost, "/v1/communities", 7, &jsrv1.CreateCommunityRequest{Slug: "steel", Name: "Steel"})
	if rec.Code != http.StatusInternalServerError || len(store.created) != inviteCodeAttempts {
		t.Fatalf("status %d after %d attempts", rec.Code, len(store.created))
	}
}

func TestCreateCommunityErrors(t *testing.T) {
	store := newFakeStore()
	store.createErrs = []error{ErrSlugTaken}
	mux, _ := newMux(store, nil)
	if rec := do(t, mux, http.MethodPost, "/v1/communities", 7, &jsrv1.CreateCommunityRequest{Slug: "nit-jsr", Name: "NIT"}); rec.Code != http.StatusConflict {
		t.Fatalf("taken slug: status %d", rec.Code)
	}
	bad := []*jsrv1.CreateCommunityRequest{
		{Slug: "ab", Name: "x"},
		{Slug: "-abc", Name: "x"},
		{Slug: "abc-", Name: "x"},
		{Slug: "a_b_c", Name: "x"},
		{Slug: strings.Repeat("a", 33), Name: "x"},
		{Slug: "valid", Name: ""},
		{Slug: "valid", Name: strings.Repeat("n", 65)},
		{Slug: "valid", Name: "line\nbreak"},
		{Slug: "valid", Name: "x", Description: strings.Repeat("d", 1001)},
		{Slug: "valid", Name: "x", Category: strings.Repeat("c", 33)},
		{Slug: "valid", Name: "x", IconKey: strings.Repeat("k", 257)},
	}
	before := len(store.created)
	for _, req := range bad {
		if rec := do(t, mux, http.MethodPost, "/v1/communities", 7, req); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: status %d, want 400", req, rec.Code)
		}
	}
	if len(store.created) != before {
		t.Fatal("invalid request reached the store")
	}
}

func TestJoin(t *testing.T) {
	store := newFakeStore()
	mux, _ := newMux(store, nil)

	rec := do(t, mux, http.MethodPost, "/v1/communities/join", 7,
		&jsrv1.JoinCommunityRequest{Target: &jsrv1.JoinCommunityRequest_InviteCode{InviteCode: " jsrtech "}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var c jsrv1.Community
	decode(t, rec, &c)
	if c.GetId() != 10 {
		t.Fatalf("community %v", &c)
	}
	rec = do(t, mux, http.MethodPost, "/v1/communities/join", 7,
		&jsrv1.JoinCommunityRequest{Target: &jsrv1.JoinCommunityRequest_CommunityId{CommunityId: 20}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if store.joins[0] != (JoinTarget{Code: "jsrtech"}) || store.joins[1] != (JoinTarget{CommunityID: 20}) {
		t.Fatalf("targets %+v", store.joins)
	}
	for _, bits := range store.joinRoleBits {
		if bits != rbac.PermRead|rbac.PermSend|rbac.PermUpload { // rbac.RoleMember
			t.Fatalf("join role bits %b", bits)
		}
	}

	for _, req := range []*jsrv1.JoinCommunityRequest{
		{},
		{Target: &jsrv1.JoinCommunityRequest_InviteCode{InviteCode: "  "}},
		{Target: &jsrv1.JoinCommunityRequest_CommunityId{CommunityId: -1}},
	} {
		if rec := do(t, mux, http.MethodPost, "/v1/communities/join", 7, req); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: status %d, want 400", req, rec.Code)
		}
	}

	store.joinErr = ErrNotFound
	rec = do(t, mux, http.MethodPost, "/v1/communities/join", 7,
		&jsrv1.JoinCommunityRequest{Target: &jsrv1.JoinCommunityRequest_InviteCode{InviteCode: "NOPE"}})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown code: status %d", rec.Code)
	}
}

func TestDiscover(t *testing.T) {
	store := newFakeStore()
	store.discoverResult = []*jsrv1.Community{{Id: 10, Name: "Jamshedpur Tech", MemberCount: 42}}
	mux, _ := newMux(store, nil)

	rec := do(t, mux, http.MethodGet, "/v1/communities/discover?q=+tech+&category=Tech", 7, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var resp jsrv1.DiscoverCommunitiesResponse
	decode(t, rec, &resp)
	if len(resp.GetCommunities()) != 1 || resp.GetCommunities()[0].GetMemberCount() != 42 {
		t.Fatalf("response %v", &resp)
	}
	want := DiscoverFilter{Query: "tech", Category: "Tech", Limit: discoverLimit}
	if store.discoverCalls[0] != want {
		t.Fatalf("filter %+v, want %+v", store.discoverCalls[0], want)
	}
	if rec := do(t, mux, http.MethodGet, "/v1/communities/discover?q="+strings.Repeat("x", 65), 7, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("long q: status %d", rec.Code)
	}
}

func TestRoutesRequireAuth(t *testing.T) {
	store := newFakeStore()
	mux, _ := newMux(store, nil)
	for _, rt := range []struct{ method, path string }{
		{http.MethodGet, "/v1/communities/discover"},
		{http.MethodPost, "/v1/communities"},
		{http.MethodPost, "/v1/communities/join"},
		{http.MethodPost, "/v1/communities/10/channels"},
		{http.MethodGet, "/v1/communities/10/members"},
	} {
		if rec := do(t, mux, rt.method, rt.path, 0, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: status %d, want 401", rt.method, rt.path, rec.Code)
		}
	}
	if len(store.discoverCalls)+len(store.created)+len(store.joins)+len(store.channels)+store.membersCalls != 0 {
		t.Fatal("unauthenticated request reached the store")
	}
}

func TestAuthFromContext(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if _, ok := AuthFromContext(nil)(req); ok {
		t.Fatal("nil lookup authenticated")
	}
	zero := func(context.Context) (int64, bool) { return 0, true }
	if _, ok := AuthFromContext(zero)(req); ok {
		t.Fatal("user id 0 authenticated")
	}
	seven := func(context.Context) (int64, bool) { return 7, true }
	if id, ok := AuthFromContext(seven)(req); !ok || id != 7 {
		t.Fatalf("got %d %v", id, ok)
	}
}

func TestNewInviteCode(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		c := newInviteCode()
		if !validInviteCode(c) {
			t.Fatalf("invalid code %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 999 {
		t.Fatalf("only %d unique codes of 1000", len(seen))
	}
}

func TestEscapeLike(t *testing.T) {
	if got := escapeLike(`50%_off\`); got != `50\%\_off\\` {
		t.Fatalf("escapeLike = %q", got)
	}
}

func TestNormalizeChannelName(t *testing.T) {
	for in, want := range map[string]string{
		"General":         "general",
		"  Tech   Jobs  ": "tech-jobs",
		"नमस्ते जमशेदपुर": "नमस्ते-जमशेदपुर",
		"build_log-2": "build_log-2",
		"a.b":         "",
		"#general":    "",
	} {
		got, ok := normalizeChannelName(in)
		if want == "" {
			if ok {
				t.Errorf("%q accepted as %q", in, got)
			}
			continue
		}
		if !ok || got != want {
			t.Errorf("normalizeChannelName(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

func validInviteCode(c string) bool {
	if len(c) != inviteCodeLen {
		return false
	}
	for _, r := range c {
		if !strings.ContainsRune(inviteAlphabet, r) {
			return false
		}
	}
	return true
}

func ptr[T any](v T) *T { return &v }
