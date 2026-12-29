// Package mappins implements the Jamshedpur Radar map pin API in core-api:
// listing with delta sync, creating, voting on and removing pins, plus the
// expiry sweeper.
//
// Every public state change writes one event_outbox row on natsub.MapDelta
// in the same transaction (transactional outbox). Its payload is a binary
// ServerFrame{map_delta: MapPinDelta}, which gateway-ws forwards to every
// socket subscribed to the map. Broadcast pins carry my_vote = 0; clients
// keep their local value.
//
// Shadowbanned users: their pins are stored and returned to themselves by
// GET /v1/map/pins, but nothing is written to the outbox and other viewers
// never see them. Their votes are stored (counted = FALSE) so they see their
// own vote, but they never change public counters, TTLs or crowd-clear state.
// A vote they cast before the shadowban stays stored as it was (counted =
// TRUE) when they change it, so lifting the ban never double-counts.
package mappins

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/outbox"
)

// Error codes returned in httpx.WriteError bodies, in addition to the httpx
// transport codes.
const (
	CodeUnauthenticated = "unauthenticated"
	CodeNotFound        = "not_found"
	CodeInvalidArgument = "invalid_argument"
	CodeActivePinLimit  = "active_pin_limit"
)

const maxRequestBytes int64 = 16 << 10

// IDGenerator issues Snowflake IDs; *snowflake.Generator implements it.
type IDGenerator interface {
	Next() (int64, error)
}

var _ IDGenerator = (*snowflake.Generator)(nil)

// Config holds the Handler dependencies.
type Config struct {
	Store Store
	IDs   IDGenerator
	// CreateRate limits pin creation per user (production: Valkey prefix
	// "rl:map-pin:", Burst 2, Interval 10m). Moderator TOLL_INFRA pins are
	// exempt. Limiter errors fail closed with 503.
	CreateRate httpx.RateLimiter
	// VoteRate limits votes per user (production: "rl:map-vote:", Burst 30,
	// Interval 2s). Limiter errors fail closed with 503.
	VoteRate httpx.RateLimiter
	// OutboxWake is signalled after a commit that wrote outbox rows; pass
	// outbox.Relay.WakeCh(). Nil leaves delivery to the relay's next poll.
	OutboxWake chan<- struct{}
	Logger     *slog.Logger
	// Now is the clock for pin lifetimes. Nil uses time.Now.
	Now func() time.Time
}

// Handler serves the map pin endpoints.
type Handler struct {
	store      Store
	ids        IDGenerator
	createRate httpx.RateLimiter
	voteRate   httpx.RateLimiter
	wake       chan<- struct{}
	log        *slog.Logger
	now        func() time.Time
}

// New validates cfg and returns a Handler.
func New(cfg Config) (*Handler, error) {
	switch {
	case cfg.Store == nil:
		return nil, errors.New("mappins: Config.Store is required")
	case cfg.IDs == nil:
		return nil, errors.New("mappins: Config.IDs is required")
	case cfg.CreateRate == nil || cfg.VoteRate == nil:
		return nil, errors.New("mappins: Config.CreateRate and Config.VoteRate are required")
	}
	h := &Handler{
		store:      cfg.Store,
		ids:        cfg.IDs,
		createRate: cfg.CreateRate,
		voteRate:   cfg.VoteRate,
		wake:       cfg.OutboxWake,
		log:        cfg.Logger,
		now:        cfg.Now,
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	if h.now == nil {
		h.now = time.Now
	}
	return h, nil
}

// RegisterRoutes mounts the map endpoints on mux behind authMw.
// userIDFromCtx extracts the authenticated user ID that authMw stored in the
// request context; requests without one get 401.
//
//	GET    /v1/map/pins?since=<unix_ms>  -> ListMapPinsResponse
//	POST   /v1/map/pins                  CreateMapPinRequest -> MapPin (201 new, 200 nonce replay)
//	POST   /v1/map/pins/{id}/vote        VoteMapPinRequest   -> VoteMapPinResponse
//	DELETE /v1/map/pins/{id}                                 -> 204
func (h *Handler) RegisterRoutes(mux *http.ServeMux, authMw func(http.Handler) http.Handler, userIDFromCtx func(context.Context) (int64, bool)) {
	if mux == nil || authMw == nil || userIDFromCtx == nil {
		panic("mappins: RegisterRoutes requires a mux, auth middleware and user ID extractor")
	}
	route := func(pattern string, fn func(http.ResponseWriter, *http.Request, int64)) {
		mux.Handle(pattern, authMw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid, ok := userIDFromCtx(r.Context())
			if !ok || uid <= 0 {
				httpx.WriteError(w, http.StatusUnauthorized, CodeUnauthenticated, "authentication required")
				return
			}
			fn(w, r, uid)
		})))
	}
	route("GET /v1/map/pins", h.list)
	route("POST /v1/map/pins", h.create)
	route("POST /v1/map/pins/{id}/vote", h.vote)
	route("DELETE /v1/map/pins/{id}", h.remove)
}

// ---------------------------------------------------------------------------
// GET /v1/map/pins

func (h *Handler) list(w http.ResponseWriter, r *http.Request, uid int64) {
	var since int64
	if s := r.URL.Query().Get("since"); s != "" {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v < 0 {
			badRequest(w, "since must be a non-negative unix time in milliseconds")
			return
		}
		since = v
	}
	res, err := h.store.List(r.Context(), uid, since)
	if err != nil {
		h.internal(w, r, "list pins", err)
		return
	}
	resp := &jsrv1.ListMapPinsResponse{
		Pins:         make([]*jsrv1.MapPin, len(res.Pins)),
		FullSnapshot: res.Full,
		NextSinceMs:  nextSinceMs(res),
		ServerTimeMs: res.DBNow.UnixMilli(),
	}
	for i, p := range res.Pins {
		resp.Pins[i] = toProto(p, true)
	}
	for _, rm := range res.Removed {
		resp.Removed = append(resp.Removed, removalProto(rm))
	}
	// Viewer-specific (my_vote, own shadowbanned pins): never cache.
	w.Header().Set("Cache-Control", "private, no-store")
	h.writeProto(w, r, http.StatusOK, resp)
}

// nextSinceMs is the cursor for the next delta sync. It normally lags the
// snapshot by SyncOverlap. When the page was truncated it also stays before
// the last returned pin: the omitted pins sort after it by (updated_at, id),
// so their updated_at is >= the last pin's and therefore > the cursor. The
// overlap re-sends a few pins, which clients dedupe by version. A truncated
// page whose last pin is older than TombstoneRetention would make the next
// call a full snapshot again; that needs over MaxListPins live pins untouched
// for a week, which only moderator TOLL_INFRA pins can be.
func nextSinceMs(res ListResult) int64 {
	next := res.DBNow.Add(-SyncOverlap)
	if res.Truncated && len(res.Pins) > 0 {
		// UnixMilli truncates, so the cursor is strictly before the pin.
		if last := res.Pins[len(res.Pins)-1].UpdatedAt.Add(-time.Millisecond); last.Before(next) {
			next = last
		}
	}
	return next.UnixMilli()
}

// ---------------------------------------------------------------------------
// POST /v1/map/pins

func (h *Handler) create(w http.ResponseWriter, r *http.Request, uid int64) {
	ctx := r.Context()
	var req jsrv1.CreateMapPinRequest
	if !h.readBody(w, r, &req) {
		return
	}
	d, err := validateCreate(&req)
	if err != nil {
		badRequest(w, err.Error())
		return
	}
	viewer, ok := h.viewer(w, r, uid)
	if !ok {
		return
	}

	// Idempotent replay: a retry of an accepted create returns the original
	// pin without spending a rate token or writing to the outbox.
	switch existing, err := h.store.FindByNonce(ctx, uid, d.Nonce); {
	case err == nil:
		h.writeProto(w, r, http.StatusOK, toProto(existing, true))
		return
	case !errors.Is(err, ErrNotFound):
		h.internal(w, r, "find by nonce", err)
		return
	}

	infra := d.Category == jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TOLL_INFRA
	if infra && !viewer.Moderator() {
		forbidden(w, msgInfraModeratorOnly)
		return
	}
	starts, expires, err := pinTimes(d.Category, h.now(), d.StartsAtMs, d.EndsAtMs)
	if err != nil {
		badRequest(w, err.Error())
		return
	}

	pin := &Pin{
		AuthorID:    uid,
		ClientNonce: d.Nonce,
		Category:    d.Category,
		Title:       d.Title,
		Description: d.Description,
		LatE6:       d.LatE6,
		LngE6:       d.LngE6,
		StartsAt:    starts,
		ExpiresAt:   expires,
		Author:      viewer.Author(),
	}
	if d.LinkedChannelID != 0 {
		link, ok := h.channelLink(w, r, d.LinkedChannelID, uid)
		if !ok {
			return
		}
		pin.LinkedChannelID, pin.LinkedCommunityID, pin.LinkedChannelName = link.ChannelID, link.CommunityID, link.Name
	}

	// Shadowbanned users are limited exactly like everyone else so the limit
	// does not reveal the shadowban.
	if !(infra && viewer.Moderator()) && !h.allow(w, r, h.createRate, uid) {
		return
	}

	if pin.ID, err = h.ids.Next(); err != nil {
		h.internal(w, r, "generate pin id", err)
		return
	}
	// The store re-checks the author's shadowban and moderator role and the
	// channel link inside its transaction; the checks above only fail fast
	// before a rate token is spent.
	in := CreateInput{Pin: pin, MaxActive: MaxActivePins}
	var emitted bool
	stored, created, err := h.store.Create(ctx, in, func(p *Pin) ([]outbox.Row, error) {
		if p.Author.Shadowbanned {
			return nil, nil
		}
		rows, err := h.deltaRows(&jsrv1.MapPinDelta{Upserted: []*jsrv1.MapPin{toProto(p, false)}})
		emitted = err == nil
		return rows, err
	})
	switch {
	case errors.Is(err, ErrTooManyActive):
		httpx.WriteError(w, http.StatusTooManyRequests, CodeActivePinLimit,
			fmt.Sprintf("you can have at most %d active pins; remove one first", MaxActivePins))
		return
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusUnauthorized, CodeUnauthenticated, "account not found")
		return
	case errors.Is(err, ErrNotModerator):
		forbidden(w, msgInfraModeratorOnly)
		return
	case writeLinkErr(w, err):
		return
	case err != nil:
		h.internal(w, r, "create pin", err)
		return
	}
	if !created {
		// A concurrent retry with the same nonce won the race.
		h.writeProto(w, r, http.StatusOK, toProto(stored, true))
		return
	}
	if emitted {
		outbox.Notify(h.wake)
	}
	h.writeProto(w, r, http.StatusCreated, toProto(stored, true))
}

const msgInfraModeratorOnly = "only map moderators can add infrastructure pins"

// channelLink checks with checkLink that a pin may link to channelID, before
// a rate token is spent. Store.Create repeats the check in its transaction.
func (h *Handler) channelLink(w http.ResponseWriter, r *http.Request, channelID, uid int64) (ChannelLink, bool) {
	link, err := h.store.ChannelLink(r.Context(), channelID, uid)
	if errors.Is(err, ErrNotFound) {
		err = ErrChannelNotFound
	}
	if err == nil {
		err = checkLink(link)
	}
	if writeLinkErr(w, err) {
		return ChannelLink{}, false
	}
	if err != nil {
		h.internal(w, r, "channel link", err)
		return ChannelLink{}, false
	}
	return link, true
}

// writeLinkErr writes the response for a channel link error and reports
// whether err was one. Non-members always get 404 so the endpoint cannot
// probe for private channels.
func writeLinkErr(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, ErrChannelNotFound):
		notFound(w, "channel not found")
	case errors.Is(err, ErrChannelNoRead):
		forbidden(w, "you cannot read this channel")
	case errors.Is(err, ErrChannelNotPublic):
		badRequest(w, "linked channel must belong to a public community")
	default:
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// POST /v1/map/pins/{id}/vote

func (h *Handler) vote(w http.ResponseWriter, r *http.Request, uid int64) {
	pinID, ok := pathID(w, r)
	if !ok {
		return
	}
	var req jsrv1.VoteMapPinRequest
	if !h.readBody(w, r, &req) {
		return
	}
	if req.PinId != 0 && req.PinId != pinID {
		badRequest(w, "pin_id does not match the URL")
		return
	}
	if req.Value != 1 && req.Value != -1 {
		badRequest(w, "value must be 1 or -1")
		return
	}
	if !h.allow(w, r, h.voteRate, uid) {
		return
	}
	viewer, ok := h.viewer(w, r, uid)
	if !ok {
		return
	}

	var emitted bool
	res, err := h.store.Vote(r.Context(), VoteInput{PinID: pinID, Voter: viewer, Value: req.Value},
		func(res VoteResult) ([]outbox.Row, error) {
			if viewer.Shadowbanned || res.Pin.Author.Shadowbanned {
				return nil, nil
			}
			delta := &jsrv1.MapPinDelta{}
			if res.Removed {
				delta.Removed = []*jsrv1.MapPinRemoval{removalProto(Removal{
					PinID: res.Pin.ID, Reason: res.Pin.RemovalReason, Version: res.Pin.Version,
				})}
			} else {
				delta.Upserted = []*jsrv1.MapPin{toProto(res.Pin, false)}
			}
			rows, err := h.deltaRows(delta)
			emitted = err == nil
			return rows, err
		})
	switch {
	case errors.Is(err, ErrNotFound):
		notFound(w, "pin not found")
		return
	case errors.Is(err, ErrOwnPin):
		forbidden(w, "you cannot vote on your own pin")
		return
	case err != nil:
		h.internal(w, r, "vote", err)
		return
	}
	if emitted {
		outbox.Notify(h.wake)
	}
	resp := &jsrv1.VoteMapPinResponse{Removed: res.Removed, MyVote: req.Value}
	if !res.Removed {
		resp.Pin = toProto(res.Pin, true)
	}
	h.writeProto(w, r, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------
// DELETE /v1/map/pins/{id}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request, uid int64) {
	pinID, ok := pathID(w, r)
	if !ok {
		return
	}
	viewer, ok := h.viewer(w, r, uid)
	if !ok {
		return
	}
	pin, err := h.store.Get(r.Context(), pinID, uid)
	if err != nil && !errors.Is(err, ErrNotFound) {
		h.internal(w, r, "load pin", err)
		return
	}
	mod := viewer.Moderator()
	author := err == nil && pin.AuthorID == uid
	if err != nil || (pin.Author.Shadowbanned && !author && !mod) {
		notFound(w, "pin not found")
		return
	}
	if pin.Permanent() && !mod {
		forbidden(w, "only map moderators can remove infrastructure pins")
		return
	}
	if !author && !mod {
		forbidden(w, "you cannot remove this pin")
		return
	}
	if pin.Deleted() || pin.Expired(h.now()) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	reason := jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_MODERATOR
	if author {
		reason = jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_AUTHOR
	}
	var emitted bool
	_, err = h.store.Remove(r.Context(), pinID, reason, func(rms []Removal) ([]outbox.Row, error) {
		delta := removalDelta(rms)
		if delta == nil {
			return nil, nil
		}
		rows, err := h.deltaRows(delta)
		emitted = err == nil
		return rows, err
	})
	if err != nil {
		h.internal(w, r, "remove pin", err)
		return
	}
	if emitted {
		outbox.Notify(h.wake)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Shared helpers

// viewer loads the caller's profile, or writes 401/500.
func (h *Handler) viewer(w http.ResponseWriter, r *http.Request, uid int64) (Viewer, bool) {
	v, err := h.store.Viewer(r.Context(), uid)
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusUnauthorized, CodeUnauthenticated, "account not found")
		return Viewer{}, false
	case err != nil:
		h.internal(w, r, "load viewer", err)
		return Viewer{}, false
	}
	return v, true
}

// allow spends one token for uid. Limiter errors fail closed (503) because
// these limits exist to stop spam.
func (h *Handler) allow(w http.ResponseWriter, r *http.Request, l httpx.RateLimiter, uid int64) bool {
	d, err := l.Allow(r.Context(), strconv.FormatInt(uid, 10))
	if err != nil {
		h.log.LogAttrs(r.Context(), slog.LevelError, "mappins: rate limiter",
			slog.String("request_id", httpx.RequestIDFrom(r.Context())),
			slog.String("error", err.Error()))
		httpx.WriteError(w, http.StatusServiceUnavailable, httpx.CodeUnavailable, "rate limiter unavailable")
		return false
	}
	if !d.Allowed {
		secs := max(1, int64(math.Ceil(d.RetryAfter.Seconds())))
		w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
		httpx.WriteError(w, http.StatusTooManyRequests, httpx.CodeRateLimited, "too many requests")
		return false
	}
	return true
}

// deltaRows wraps delta in a ServerFrame and allocates one outbox row on
// natsub.MapDelta.
func (h *Handler) deltaRows(delta *jsrv1.MapPinDelta) ([]outbox.Row, error) {
	return deltaRows(h.ids, delta)
}

func deltaRows(ids IDGenerator, delta *jsrv1.MapPinDelta) ([]outbox.Row, error) {
	payload, err := proto.Marshal(&jsrv1.ServerFrame{Payload: &jsrv1.ServerFrame_MapDelta{MapDelta: delta}})
	if err != nil {
		return nil, fmt.Errorf("marshal map delta: %w", err)
	}
	id, err := ids.Next()
	if err != nil {
		return nil, fmt.Errorf("generate outbox id: %w", err)
	}
	return []outbox.Row{{ID: id, Subject: natsub.MapDelta, Payload: payload}}, nil
}

// removalDelta builds one MapPinDelta for the removals other users may see,
// or nil when there are none.
func removalDelta(rms []Removal) *jsrv1.MapPinDelta {
	var out []*jsrv1.MapPinRemoval
	for _, rm := range rms {
		if !rm.AuthorShadowbanned {
			out = append(out, removalProto(rm))
		}
	}
	if len(out) == 0 {
		return nil
	}
	return &jsrv1.MapPinDelta{Removed: out}
}

func (h *Handler) readBody(w http.ResponseWriter, r *http.Request, msg proto.Message) bool {
	if err := httpx.ReadProto(r, msg, maxRequestBytes); err != nil {
		status, code := httpx.ReadErrorStatus(err)
		httpx.WriteError(w, status, code, "invalid request body")
		return false
	}
	return true
}

func (h *Handler) writeProto(w http.ResponseWriter, r *http.Request, status int, msg proto.Message) {
	if err := httpx.WriteProto(w, r, status, msg); err != nil {
		h.log.LogAttrs(r.Context(), slog.LevelWarn, "mappins: write response",
			slog.String("request_id", httpx.RequestIDFrom(r.Context())),
			slog.String("error", err.Error()))
	}
}

func (h *Handler) internal(w http.ResponseWriter, r *http.Request, op string, err error) {
	if r.Context().Err() != nil {
		return // client went away
	}
	h.log.LogAttrs(r.Context(), slog.LevelError, "mappins: "+op,
		slog.String("request_id", httpx.RequestIDFrom(r.Context())),
		slog.String("error", err.Error()))
	httpx.WriteError(w, http.StatusInternalServerError, httpx.CodeInternal, "internal server error")
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		badRequest(w, "id must be a positive integer")
		return 0, false
	}
	return id, true
}

func badRequest(w http.ResponseWriter, msg string) {
	httpx.WriteError(w, http.StatusBadRequest, CodeInvalidArgument, msg)
}

func forbidden(w http.ResponseWriter, msg string) {
	httpx.WriteError(w, http.StatusForbidden, httpx.CodeForbidden, msg)
}

func notFound(w http.ResponseWriter, msg string) {
	httpx.WriteError(w, http.StatusNotFound, CodeNotFound, msg)
}

// ---------------------------------------------------------------------------
// Conversion

// toProto converts a pin. forViewer keeps my_vote; broadcast frames clear it
// because every recipient gets the same bytes.
func toProto(p *Pin, forViewer bool) *jsrv1.MapPin {
	m := &jsrv1.MapPin{
		Id:                  p.ID,
		Category:            p.Category,
		Title:               p.Title,
		Description:         p.Description,
		Lat:                 float64(p.LatE6) / 1e6,
		Lng:                 float64(p.LngE6) / 1e6,
		AuthorId:            p.AuthorID,
		AuthorHandle:        p.Author.Handle,
		AuthorDisplayName:   p.Author.DisplayName,
		AuthorAvatarKey:     p.Author.AvatarKey,
		AuthorVerifiedBadge: p.Author.VerifiedBadge,
		LinkedChannelId:     p.LinkedChannelID,
		LinkedCommunityId:   p.LinkedCommunityID,
		LinkedChannelName:   p.LinkedChannelName,
		Permanent:           p.Permanent(),
		ConfirmCount:        uint32(max(0, p.ConfirmCount)),
		ClearCount:          uint32(max(0, p.ClearCount)),
		CreatedAtMs:         msOrZero(p.CreatedAt),
		UpdatedAtMs:         msOrZero(p.UpdatedAt),
		StartsAtMs:          msOrZero(p.StartsAt),
		ExpiresAtMs:         msOrZero(p.ExpiresAt),
		Version:             uint64(max(0, p.Version)),
	}
	if forViewer {
		m.MyVote = p.MyVote
	}
	return m
}

func removalProto(rm Removal) *jsrv1.MapPinRemoval {
	return &jsrv1.MapPinRemoval{PinId: rm.PinID, Reason: rm.Reason, Version: uint64(max(0, rm.Version))}
}

func msOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
