// Package communities serves community discovery, creation, joining, channel
// creation and member listing for core-api.
//
// Routes (all authenticated):
//
//	GET  /v1/communities/discover        DiscoverCommunitiesResponse (?q=, ?category=)
//	POST /v1/communities                 CreateCommunityRequest -> Community
//	POST /v1/communities/join            JoinCommunityRequest   -> Community
//	POST /v1/communities/{id}/channels   CreateChannelRequest   -> Channel
//	GET  /v1/communities/{id}/members    MembersResponse
package communities

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"google.golang.org/protobuf/proto"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
)

// AuthFunc resolves the authenticated caller of a request. It returns
// ok == false when the request carries no valid identity.
type AuthFunc func(r *http.Request) (userID int64, ok bool)

// AuthFromContext adapts a context lookup (for example a wrapper around
// auth.ClaimsFromContext) to an AuthFunc. Non-positive user IDs are rejected.
func AuthFromContext(fn func(context.Context) (int64, bool)) AuthFunc {
	if fn == nil {
		return func(*http.Request) (int64, bool) { return 0, false }
	}
	return func(r *http.Request) (int64, bool) {
		id, ok := fn(r.Context())
		return id, ok && id > 0
	}
}

// IDGenerator issues Snowflake IDs. *snowflake.Generator satisfies it.
type IDGenerator interface {
	Next() (int64, error)
}

// Limits for request validation and response sizes.
const (
	maxBodyBytes       = 16 << 10
	discoverLimit      = 50
	membersLimit       = 1000
	maxQueryRunes      = 64
	maxCategoryRunes   = 32
	maxNameRunes       = 64
	maxDescRunes       = 1000
	maxIconKeyLen      = 256
	maxChannelRunes    = 32
	maxTopicRunes      = 1024
	maxSlowmodeSec     = 6 * 60 * 60
	maxPosition        = 1<<15 - 1
	inviteCodeLen      = 8
	inviteCodeAttempts = 5
	presenceTimeout    = 500 * time.Millisecond

	defaultChannelName = "general"
)

// Error codes specific to this package; transport codes come from httpx.
const (
	codeUnauthorized = "unauthorized"
	codeNotFound     = "not_found"
	codeConflict     = "conflict"
)

var slugRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{1,30})[a-z0-9]$`)

// Service holds the dependencies of the communities handlers.
type Service struct {
	store         Store
	ids           IDGenerator
	presence      Presence
	log           *slog.Logger
	newInviteCode func() string
}

// NewService returns a Service. A nil presence reports every member offline;
// a nil logger uses slog.Default().
func NewService(store Store, ids IDGenerator, presence Presence, log *slog.Logger) *Service {
	if presence == nil {
		presence = NoPresence{}
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: store, ids: ids, presence: presence, log: log, newInviteCode: newInviteCode}
}

// RegisterRoutes mounts the community routes on mux behind authMw.
// userIDFromCtx reads the caller set by authMw; requests without a caller get
// 401 even if authMw lets them through. A nil authMw is treated as identity.
func (s *Service) RegisterRoutes(mux *http.ServeMux, authMw func(http.Handler) http.Handler, userIDFromCtx func(context.Context) (int64, bool)) {
	if authMw == nil {
		authMw = func(h http.Handler) http.Handler { return h }
	}
	auth := AuthFromContext(userIDFromCtx)
	handle := func(pattern string, fn func(http.ResponseWriter, *http.Request, int64)) {
		mux.Handle(pattern, authMw(authed(auth, fn)))
	}
	handle("GET /v1/communities/discover", s.discover)
	handle("POST /v1/communities", s.createCommunity)
	handle("POST /v1/communities/join", s.join)
	handle("POST /v1/communities/{id}/channels", s.createChannel)
	handle("GET /v1/communities/{id}/members", s.members)
}

func authed(auth AuthFunc, fn func(http.ResponseWriter, *http.Request, int64)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, ok := auth(r)
		if !ok {
			httpx.WriteError(w, http.StatusUnauthorized, codeUnauthorized, "authentication required")
			return
		}
		fn(w, r, userID)
	})
}

func (s *Service) discover(w http.ResponseWriter, r *http.Request, _ int64) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	if !validText(q, maxQueryRunes) || !validText(category, maxCategoryRunes) {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "q or category too long")
		return
	}
	list, err := s.store.Discover(r.Context(), DiscoverFilter{Query: q, Category: category, Limit: discoverLimit})
	if err != nil {
		s.internal(w, r, "discover communities", err)
		return
	}
	s.write(w, r, http.StatusOK, &jsrv1.DiscoverCommunitiesResponse{Communities: list})
}

func (s *Service) createCommunity(w http.ResponseWriter, r *http.Request, userID int64) {
	var req jsrv1.CreateCommunityRequest
	if !readBody(w, r, &req) {
		return
	}
	in, msg := validateCreate(&req)
	if msg != "" {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, msg)
		return
	}
	communityID, err := s.ids.Next()
	if err != nil {
		s.internal(w, r, "community id", err)
		return
	}
	channelID, err := s.ids.Next()
	if err != nil {
		s.internal(w, r, "channel id", err)
		return
	}
	in.ID = communityID
	in.OwnerID = userID
	in.OwnerRoleBits = rbac.RoleOwner
	in.DefaultChannel = NewChannel{
		ID:   channelID,
		Name: defaultChannelName,
		Kind: int16(rbac.ChannelKindText),
	}

	for attempt := 1; ; attempt++ {
		in.InviteCode = s.newInviteCode()
		c, err := s.store.CreateCommunity(r.Context(), in)
		switch {
		case err == nil:
			s.write(w, r, http.StatusCreated, c)
			return
		case errors.Is(err, ErrSlugTaken):
			httpx.WriteError(w, http.StatusConflict, codeConflict, "slug already taken")
			return
		case errors.Is(err, ErrInviteCodeTaken) && attempt < inviteCodeAttempts:
			continue
		default:
			s.internal(w, r, "create community", err)
			return
		}
	}
}

func (s *Service) join(w http.ResponseWriter, r *http.Request, userID int64) {
	var req jsrv1.JoinCommunityRequest
	if !readBody(w, r, &req) {
		return
	}
	var t JoinTarget
	switch target := req.GetTarget().(type) {
	case *jsrv1.JoinCommunityRequest_CommunityId:
		t.CommunityID = target.CommunityId
		if t.CommunityID <= 0 {
			httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid community_id")
			return
		}
	case *jsrv1.JoinCommunityRequest_InviteCode:
		t.Code = strings.TrimSpace(target.InviteCode)
		if t.Code == "" || !validText(t.Code, maxQueryRunes) {
			httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid invite_code")
			return
		}
	default:
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "community_id or invite_code required")
		return
	}
	c, err := s.store.Join(r.Context(), t, userID, rbac.RoleMember)
	switch {
	case err == nil:
		s.write(w, r, http.StatusOK, c)
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, codeNotFound, "community not found")
	default:
		s.internal(w, r, "join community", err)
	}
}

func (s *Service) createChannel(w http.ResponseWriter, r *http.Request, userID int64) {
	communityID, ok := pathID(w, r)
	if !ok {
		return
	}
	var req jsrv1.CreateChannelRequest
	if !readBody(w, r, &req) {
		return
	}
	if req.GetCommunityId() != 0 && req.GetCommunityId() != communityID {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "community_id does not match path")
		return
	}
	kind, err := KindFromProto(req.GetKind())
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid channel kind")
		return
	}
	name, ok := normalizeChannelName(req.GetName())
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid channel name")
		return
	}
	topic := strings.TrimSpace(req.GetTopic())
	if !validText(topic, maxTopicRunes) {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid topic")
		return
	}
	if req.GetSlowmodeSec() > maxSlowmodeSec || req.GetPosition() > maxPosition {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "slowmode_sec or position out of range")
		return
	}

	bits, err := s.store.MemberRoleBits(r.Context(), communityID, userID)
	switch {
	case errors.Is(err, ErrNotMember):
		httpx.WriteError(w, http.StatusForbidden, httpx.CodeForbidden, "not a member of this community")
		return
	case err != nil:
		s.internal(w, r, "member role", err)
		return
	}
	if !CanManageChannels(bits) {
		httpx.WriteError(w, http.StatusForbidden, httpx.CodeForbidden, "manage channels permission required")
		return
	}

	id, err := s.ids.Next()
	if err != nil {
		s.internal(w, r, "channel id", err)
		return
	}
	ch, err := s.store.CreateChannel(r.Context(), NewChannel{
		ID:          id,
		CommunityID: communityID,
		Name:        name,
		Topic:       topic,
		Kind:        kind,
		SlowmodeSec: int16(req.GetSlowmodeSec()),
		Position:    int16(req.GetPosition()),
	})
	switch {
	case err == nil:
		s.write(w, r, http.StatusCreated, ch)
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, codeNotFound, "community not found")
	default:
		s.internal(w, r, "create channel", err)
	}
}

func (s *Service) members(w http.ResponseWriter, r *http.Request, userID int64) {
	communityID, ok := pathID(w, r)
	if !ok {
		return
	}
	bits, err := s.store.MemberRoleBits(r.Context(), communityID, userID)
	switch {
	case errors.Is(err, ErrNotMember):
		httpx.WriteError(w, http.StatusForbidden, httpx.CodeForbidden, "not a member of this community")
		return
	case err != nil:
		s.internal(w, r, "member role", err)
		return
	}
	if !rbac.Has(bits, rbac.PermRead) {
		httpx.WriteError(w, http.StatusForbidden, httpx.CodeForbidden, "read permission required")
		return
	}

	list, err := s.store.Members(r.Context(), communityID, membersLimit)
	if err != nil {
		s.internal(w, r, "list members", err)
		return
	}
	if len(list) > 0 {
		ids := make([]int64, len(list))
		for i, m := range list {
			ids[i] = m.GetUserId()
		}
		ctx, cancel := context.WithTimeout(r.Context(), presenceTimeout)
		online, err := s.presence.Online(ctx, ids)
		cancel()
		if err != nil {
			// Presence is best effort: report everyone offline.
			s.log.LogAttrs(r.Context(), slog.LevelWarn, "presence lookup failed",
				slog.String("request_id", httpx.RequestIDFrom(r.Context())),
				slog.String("error", err.Error()))
		} else {
			for i, m := range list {
				m.Online = i < len(online) && online[i]
			}
		}
	}
	s.write(w, r, http.StatusOK, &jsrv1.MembersResponse{Members: list})
}

// ---------------------------------------------------------------------------
// Helpers

func (s *Service) write(w http.ResponseWriter, r *http.Request, status int, msg proto.Message) {
	if err := httpx.WriteProto(w, r, status, msg); err != nil {
		s.log.LogAttrs(r.Context(), slog.LevelWarn, "write response",
			slog.String("request_id", httpx.RequestIDFrom(r.Context())),
			slog.String("error", err.Error()))
	}
}

func (s *Service) internal(w http.ResponseWriter, r *http.Request, op string, err error) {
	s.log.LogAttrs(r.Context(), slog.LevelError, "communities: "+op,
		slog.String("request_id", httpx.RequestIDFrom(r.Context())),
		slog.String("error", err.Error()))
	httpx.WriteError(w, http.StatusInternalServerError, httpx.CodeInternal, "internal error")
}

func readBody(w http.ResponseWriter, r *http.Request, msg proto.Message) bool {
	if err := httpx.ReadProto(r, msg, maxBodyBytes); err != nil {
		status, code := httpx.ReadErrorStatus(err)
		httpx.WriteError(w, status, code, "invalid request body")
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid community id")
		return 0, false
	}
	return id, true
}

// validText reports whether s is valid UTF-8 without control characters and
// at most maxRunes runes long.
func validText(s string, maxRunes int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxRunes {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) && c != '\n' {
			return false
		}
	}
	return true
}

func validateCreate(req *jsrv1.CreateCommunityRequest) (NewCommunity, string) {
	c := NewCommunity{
		Slug:        strings.ToLower(strings.TrimSpace(req.GetSlug())),
		Name:        strings.TrimSpace(req.GetName()),
		Description: strings.TrimSpace(req.GetDescription()),
		IconKey:     strings.TrimSpace(req.GetIconKey()),
		Category:    strings.TrimSpace(req.GetCategory()),
		IsPublic:    req.GetIsPublic(),
	}
	switch {
	case !slugRE.MatchString(c.Slug):
		return c, "slug must be 3-32 characters of a-z, 0-9 and '-'"
	case c.Name == "" || !validText(c.Name, maxNameRunes) || strings.ContainsRune(c.Name, '\n'):
		return c, "name must be 1-64 characters"
	case !validText(c.Description, maxDescRunes):
		return c, "description too long"
	case !validText(c.Category, maxCategoryRunes) || strings.ContainsRune(c.Category, '\n'):
		return c, "invalid category"
	case len(c.IconKey) > maxIconKeyLen || !validText(c.IconKey, maxIconKeyLen) || strings.ContainsRune(c.IconKey, '\n'):
		return c, "invalid icon_key"
	}
	return c, ""
}

// normalizeChannelName lowercases name, turns runs of spaces into '-' and
// accepts letters (with combining marks, so Devanagari works), digits, '-'
// and '_' up to maxChannelRunes.
func normalizeChannelName(name string) (string, bool) {
	name = strings.Join(strings.Fields(strings.ToLower(name)), "-")
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxChannelRunes {
		return "", false
	}
	for _, c := range name {
		if !unicode.IsLetter(c) && !unicode.IsMark(c) && !unicode.IsDigit(c) && c != '-' && c != '_' {
			return "", false
		}
	}
	return name, true
}

// inviteAlphabet has 32 symbols without the look-alikes 0/O and 1/I, so a
// random byte masked to 5 bits picks a symbol without modulo bias.
const inviteAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func newInviteCode() string {
	var b [inviteCodeLen]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never returns an error
	for i := range b {
		b[i] = inviteAlphabet[b[i]&31]
	}
	return string(b[:])
}
