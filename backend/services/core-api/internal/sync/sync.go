// Package sync serves the cold-start bootstrap snapshot and cursor-based
// delta sync for core-api.
//
// Routes (all authenticated, Protobuf with Zstd when the client accepts it):
//
//	GET  /v1/bootstrap   BootstrapResponse
//	POST /v1/sync        SyncRequest -> SyncResponse
//
// Import this package with an alias (for example syncapi) where the standard
// library sync package is also needed.
package sync

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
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

const (
	// PageSize is the maximum number of messages returned per channel by
	// POST /v1/sync. has_more reports that more messages follow the last one.
	PageSize = 100
	// MaxPageBytes is the per-channel budget of encoded message bytes. A page
	// stops early, with has_more set, when the next message would exceed it.
	MaxPageBytes = 256 << 10
	// MaxCursors bounds the channels one sync request may ask for. Larger
	// batches get 400 invalid_argument; clients split them.
	//
	// Worst case a response carries MaxCursors pages of MaxPageBytes plus one
	// message each (bodies are at most 4,000 characters, 16 KB in UTF-8):
	// about 13 MiB before reactions, held roughly twice while it is
	// marshalled. That leaves core-api's 256 MiB container limit room for
	// concurrent requests.
	MaxCursors = 50

	maxBodyBytes        = 64 << 10
	codeUnauthorized    = "unauthorized"
	codeNotFound        = "not_found"
	codeInvalidArgument = "invalid_argument"
)

// Service holds the dependencies of the bootstrap and sync handlers.
type Service struct {
	store Store
	log   *slog.Logger
	now   func() time.Time
}

// NewService returns a Service. A nil logger uses slog.Default().
func NewService(store Store, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: store, log: log, now: time.Now}
}

// RegisterRoutes mounts the bootstrap and sync routes on mux behind authMw.
// userIDFromCtx reads the caller set by authMw; requests without a caller get
// 401 even if authMw lets them through. A nil authMw is treated as identity.
func (s *Service) RegisterRoutes(mux *http.ServeMux, authMw func(http.Handler) http.Handler, userIDFromCtx func(context.Context) (int64, bool)) {
	if authMw == nil {
		authMw = func(h http.Handler) http.Handler { return h }
	}
	auth := AuthFromContext(userIDFromCtx)
	mux.Handle("GET /v1/bootstrap", authMw(authed(auth, s.bootstrap)))
	mux.Handle("POST /v1/sync", authMw(authed(auth, s.sync)))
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

func (s *Service) bootstrap(w http.ResponseWriter, r *http.Request, userID int64) {
	resp, err := s.store.Bootstrap(r.Context(), userID)
	switch {
	case err == nil:
	case errors.Is(err, ErrUserNotFound):
		httpx.WriteError(w, http.StatusNotFound, codeNotFound, "user not found")
		return
	default:
		s.internal(w, r, "bootstrap", err)
		return
	}
	resp.ServerTimeMs = s.now().UnixMilli()
	s.write(w, r, resp)
}

func (s *Service) sync(w http.ResponseWriter, r *http.Request, userID int64) {
	var req jsrv1.SyncRequest
	if err := httpx.ReadProto(r, &req, maxBodyBytes); err != nil {
		status, code := httpx.ReadErrorStatus(err)
		httpx.WriteError(w, status, code, "invalid request body")
		return
	}
	if len(req.GetCursors()) > MaxCursors {
		httpx.WriteError(w, http.StatusBadRequest, codeInvalidArgument,
			"too many cursors: at most "+strconv.Itoa(MaxCursors)+" per request")
		return
	}
	cursors, msg := normalizeCursors(req.GetCursors())
	if msg != "" {
		httpx.WriteError(w, http.StatusBadRequest, httpx.CodeBadRequest, msg)
		return
	}
	resp := &jsrv1.SyncResponse{ServerTimeMs: s.now().UnixMilli()}
	if len(cursors) == 0 {
		s.write(w, r, resp)
		return
	}

	pages, err := s.store.Sync(r.Context(), userID, cursors, PageLimits{Messages: PageSize, Bytes: MaxPageBytes})
	switch {
	case err == nil:
	case errors.Is(err, ErrForbidden):
		// Reject the whole batch so a client cannot probe channel IDs.
		httpx.WriteError(w, http.StatusForbidden, httpx.CodeForbidden, "not a member of every requested channel")
		return
	default:
		s.internal(w, r, "sync", err)
		return
	}
	resp.Channels = pages
	s.write(w, r, resp)
}

// normalizeCursors validates cursors and merges duplicate channels, keeping
// the lowest last_seen_id so no message is skipped. Order of first appearance
// is preserved. The handler enforces MaxCursors first.
func normalizeCursors(in []*jsrv1.SyncChannelCursor) ([]Cursor, string) {
	out := make([]Cursor, 0, len(in))
	index := make(map[int64]int, len(in))
	for _, c := range in {
		if c.GetChannelId() <= 0 || c.GetLastSeenId() < 0 {
			return nil, "invalid cursor"
		}
		if i, dup := index[c.GetChannelId()]; dup {
			out[i].LastSeenID = min(out[i].LastSeenID, c.GetLastSeenId())
			continue
		}
		index[c.GetChannelId()] = len(out)
		out = append(out, Cursor{ChannelID: c.GetChannelId(), LastSeenID: c.GetLastSeenId()})
	}
	return out, ""
}

func (s *Service) write(w http.ResponseWriter, r *http.Request, msg proto.Message) {
	if err := httpx.WriteProto(w, r, http.StatusOK, msg); err != nil {
		s.log.LogAttrs(r.Context(), slog.LevelWarn, "write response",
			slog.String("request_id", httpx.RequestIDFrom(r.Context())),
			slog.String("error", err.Error()))
	}
}

func (s *Service) internal(w http.ResponseWriter, r *http.Request, op string, err error) {
	s.log.LogAttrs(r.Context(), slog.LevelError, "sync: "+op,
		slog.String("request_id", httpx.RequestIDFrom(r.Context())),
		slog.String("error", err.Error()))
	httpx.WriteError(w, http.StatusInternalServerError, httpx.CodeInternal, "internal error")
}
