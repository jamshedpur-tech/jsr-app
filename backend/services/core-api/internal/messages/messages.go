// Package messages implements the core-api messaging write path: sending,
// editing, deleting and reacting to messages, read acknowledgements and
// channel history.
//
// Every state change that other clients must see is written to event_outbox
// in the same transaction as the change itself (transactional outbox). The
// outbox relay (internal/outbox) publishes those rows to NATS JetStream, and
// gateway-ws fans them out. After a commit the handler signals the relay's
// wake channel so delivery does not wait for the next poll.
//
// Outbox payloads are binary jsr.v1.ServerFrame messages:
//
//   - natsub.ChannelMsg(channelID): ServerFrame{message_created | message_updated |
//     message_deleted | reaction_updated}, forwarded to sockets as-is.
//   - natsub.NotifyPush: the same ServerFrame{message_created} bytes, written only
//     when the message mentions somebody. Message.mentions holds the recipients,
//     already filtered to community members other than the author.
//
// Shadowbanned authors: their writes succeed and are visible to themselves
// through the HTTP responses and history, but no outbox event is written, the
// channel's last_message_id is not advanced and mention counters are not
// bumped, so nobody else can observe them.
package messages

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
)

// Limits enforced by the handlers.
const (
	MaxBodyRunes        = 4000 // matches the messages.body CHECK constraint
	MaxAttachments      = 10
	MaxObjectKeyBytes   = 512
	MaxBlurhashBytes    = 128
	MaxMentions         = 50
	MaxReactionEmojis   = 20 // distinct emojis per message
	MaxEmojiBytes       = 64
	DefaultHistoryLimit = 50
	MaxHistoryLimit     = 100

	maxRequestBytes int64 = 64 << 10
)

// Error codes returned in httpx.WriteError bodies, in addition to the httpx
// transport codes.
const (
	CodeUnauthenticated = "unauthenticated"
	CodeNotFound        = "not_found"
	CodeInvalidArgument = "invalid_argument"
	CodeMuted           = "muted"
	CodeSlowmode        = "slowmode"
)

// IDGenerator issues Snowflake IDs; *snowflake.Generator implements it.
type IDGenerator interface {
	Next() (int64, error)
}

var _ IDGenerator = (*snowflake.Generator)(nil)

// Config holds the Handler dependencies.
type Config struct {
	Store Store
	IDs   IDGenerator
	// Slowmode enforces channels.slowmode_sec. Nil uses a process-local
	// MemorySlowmode (development and single-instance setups).
	Slowmode Slowmode
	// OutboxWake is signalled (non-blocking) after a commit that wrote outbox
	// rows; pass outbox.Relay.WakeCh(). Nil disables the signal and the relay
	// picks rows up on its next poll.
	OutboxWake chan<- struct{}
	Logger     *slog.Logger
	// Now is the clock used for mute checks. Nil uses time.Now.
	Now func() time.Time
}

// Handler serves the messaging endpoints.
type Handler struct {
	store    Store
	ids      IDGenerator
	slowmode Slowmode
	wake     chan<- struct{}
	log      *slog.Logger
	now      func() time.Time
}

// New validates cfg and returns a Handler.
func New(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, errors.New("messages: Config.Store is required")
	}
	if cfg.IDs == nil {
		return nil, errors.New("messages: Config.IDs is required")
	}
	h := &Handler{
		store:    cfg.Store,
		ids:      cfg.IDs,
		slowmode: cfg.Slowmode,
		wake:     cfg.OutboxWake,
		log:      cfg.Logger,
		now:      cfg.Now,
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.slowmode == nil {
		h.slowmode = NewMemorySlowmode(h.now)
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	return h, nil
}

// RegisterRoutes mounts the messaging endpoints on mux behind authMw.
// userIDFromCtx extracts the authenticated user ID that authMw stored in the
// request context; requests without one get 401.
//
//	POST   /v1/messages                    SendMessageRequest   -> Message (201 new, 200 replay)
//	PATCH  /v1/messages/{id}               EditMessageRequest   -> Message
//	DELETE /v1/messages/{id}               DeleteMessageRequest or ?channel_id= -> 204
//	PUT    /v1/messages/{id}/reactions     ToggleReactionRequest -> ReactionUpdated (POST also accepted)
//	POST   /v1/channels/{id}/read          AckReadRequest       -> 204
//	GET    /v1/channels/{id}/history       ?before=&limit=      -> HistoryResponse
func (h *Handler) RegisterRoutes(mux *http.ServeMux, authMw func(http.Handler) http.Handler, userIDFromCtx func(context.Context) (int64, bool)) {
	if mux == nil || authMw == nil || userIDFromCtx == nil {
		panic("messages: RegisterRoutes requires a mux, auth middleware and user ID extractor")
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
	route("POST /v1/messages", h.send)
	route("PATCH /v1/messages/{id}", h.edit)
	route("DELETE /v1/messages/{id}", h.remove)
	route("PUT /v1/messages/{id}/reactions", h.toggleReaction)
	// The KMP client (JsrApiClient.toggleReaction) posts to the same path.
	route("POST /v1/messages/{id}/reactions", h.toggleReaction)
	route("POST /v1/channels/{id}/read", h.ackRead)
	route("GET /v1/channels/{id}/history", h.history)
}

// ---------------------------------------------------------------------------
// POST /v1/messages

func (h *Handler) send(w http.ResponseWriter, r *http.Request, uid int64) {
	ctx := r.Context()
	var req jsrv1.SendMessageRequest
	if !h.readBody(w, r, &req) {
		return
	}
	nonce, atts, err := validateSend(&req)
	if err != nil {
		badRequest(w, err.Error())
		return
	}

	acc, ok := h.access(w, r, req.ChannelId, uid)
	if !ok {
		return
	}
	if !rbac.CanSendInChannel(acc.RoleBits, acc.Kind) {
		forbidden(w, "you cannot send messages in this channel")
		return
	}
	if len(atts) > 0 && !canUpload(acc.RoleBits) {
		forbidden(w, "you cannot attach files in this community")
		return
	}

	// Idempotent replay: a retry of an accepted send returns the original
	// message without touching slowmode, the outbox or the wake channel.
	switch existing, err := h.store.FindByNonce(ctx, req.ChannelId, uid, nonce); {
	case err == nil:
		h.writeProto(w, r, http.StatusOK, toProto(existing, true))
		return
	case !errors.Is(err, ErrNotFound):
		h.internal(w, r, "find by nonce", err)
		return
	}

	if h.muted(acc) {
		httpx.WriteError(w, http.StatusForbidden, CodeMuted, "you are muted in this community")
		return
	}
	if req.ReplyToId != 0 {
		target, err := h.store.GetMessage(ctx, req.ChannelId, req.ReplyToId)
		if err != nil && !errors.Is(err, ErrNotFound) {
			h.internal(w, r, "load reply target", err)
			return
		}
		if err != nil || target.Deleted() || !visibleTo(target, uid) {
			badRequest(w, "reply_to_id does not reference a message in this channel")
			return
		}
	}
	if len(atts) > 0 {
		if !h.resolveAttachments(w, r, uid, atts) {
			return
		}
	}
	mentions, err := h.resolveMentions(ctx, acc.CommunityID, uid, req.Mentions)
	if err != nil {
		h.internal(w, r, "resolve mentions", err)
		return
	}

	var releaseSlot SlowmodeRelease
	if acc.SlowmodeSec > 0 {
		var retry time.Duration
		releaseSlot, retry, err = h.slowmode.Acquire(ctx, req.ChannelId, uid, time.Duration(acc.SlowmodeSec)*time.Second)
		if err != nil {
			h.internal(w, r, "slowmode", err)
			return
		}
		if releaseSlot == nil {
			// A concurrent retry of this same send may hold the slot; answer
			// it like any other replay.
			if existing, err := h.store.FindByNonce(ctx, req.ChannelId, uid, nonce); err == nil {
				h.writeProto(w, r, http.StatusOK, toProto(existing, true))
				return
			}
			w.Header().Set("Retry-After", strconv.FormatInt(max(1, int64(math.Ceil(retry.Seconds()))), 10))
			httpx.WriteError(w, http.StatusTooManyRequests, CodeSlowmode, "slowmode is enabled in this channel")
			return
		}
	}
	release := func() {
		if releaseSlot != nil {
			if err := releaseSlot(context.WithoutCancel(ctx)); err != nil {
				h.log.LogAttrs(ctx, slog.LevelWarn, "messages: release slowmode", slog.String("error", err.Error()))
			}
		}
	}

	id, err := h.ids.Next()
	if err != nil {
		release()
		h.internal(w, r, "generate message id", err)
		return
	}
	rec := &Record{
		ID:          id,
		ChannelID:   req.ChannelId,
		AuthorID:    uid,
		ClientNonce: nonce,
		Body:        req.Body,
		ReplyToID:   req.ReplyToId,
		Attachments: atts,
		Mentions:    mentions,
		Author:      acc.User,
	}
	in := CreateInput{Message: rec, BumpChannel: !acc.User.Shadowbanned}
	if !acc.User.Shadowbanned {
		in.MentionCounters = mentions
	}

	var emitted bool
	stored, created, err := h.store.CreateMessage(ctx, in, func(m *Record) ([]OutboxEvent, error) {
		events, err := h.createdEvents(m)
		emitted = len(events) > 0
		return events, err
	})
	if err != nil {
		release()
		h.internal(w, r, "create message", err)
		return
	}
	if !created {
		// A concurrent retry with the same nonce won the race.
		release()
		h.writeProto(w, r, http.StatusOK, toProto(stored, true))
		return
	}
	if emitted {
		h.signalOutbox()
	}
	h.writeProto(w, r, http.StatusCreated, toProto(stored, true))
}

// createdEvents builds the outbox rows for a new message.
func (h *Handler) createdEvents(m *Record) ([]OutboxEvent, error) {
	if m.Author.Shadowbanned {
		return nil, nil
	}
	payload, err := marshalFrame(&jsrv1.ServerFrame{Payload: &jsrv1.ServerFrame_MessageCreated{
		MessageCreated: &jsrv1.MessageCreated{Message: toProto(m, false)},
	}})
	if err != nil {
		return nil, err
	}
	events, err := h.events(1, natsub.ChannelMsg(m.ChannelID), payload)
	if err != nil {
		return nil, err
	}
	if len(m.Mentions) > 0 {
		notify, err := h.events(1, natsub.NotifyPush, payload)
		if err != nil {
			return nil, err
		}
		events = append(events, notify...)
	}
	return events, nil
}

// ---------------------------------------------------------------------------
// PATCH /v1/messages/{id}

func (h *Handler) edit(w http.ResponseWriter, r *http.Request, uid int64) {
	ctx := r.Context()
	msgID, ok := pathID(w, r)
	if !ok {
		return
	}
	var req jsrv1.EditMessageRequest
	if !h.readBody(w, r, &req) {
		return
	}
	if req.MessageId != 0 && req.MessageId != msgID {
		badRequest(w, "message_id does not match the URL")
		return
	}
	if req.ChannelId <= 0 {
		badRequest(w, "channel_id is required")
		return
	}
	if err := validateBody(req.Body); err != nil {
		badRequest(w, err.Error())
		return
	}

	acc, ok := h.access(w, r, req.ChannelId, uid)
	if !ok {
		return
	}
	rec, ok := h.message(w, r, req.ChannelId, msgID, uid)
	if !ok {
		return
	}
	if rec.AuthorID != uid {
		forbidden(w, "only the author can edit a message")
		return
	}
	if !rbac.CanSendInChannel(acc.RoleBits, acc.Kind) {
		forbidden(w, "you cannot send messages in this channel")
		return
	}
	if h.muted(acc) {
		httpx.WriteError(w, http.StatusForbidden, CodeMuted, "you are muted in this community")
		return
	}
	if strings.TrimSpace(req.Body) == "" && len(rec.Attachments) == 0 {
		badRequest(w, "body must not be empty")
		return
	}
	mentions, err := h.resolveMentions(ctx, acc.CommunityID, uid, req.Mentions)
	if err != nil {
		h.internal(w, r, "resolve mentions", err)
		return
	}

	var emitted bool
	updated, err := h.store.EditMessage(ctx, EditInput{
		ChannelID: req.ChannelId,
		MessageID: msgID,
		AuthorID:  uid,
		Body:      req.Body,
		Mentions:  mentions,
		ViewerID:  uid,
	}, func(m *Record) ([]OutboxEvent, error) {
		if acc.User.Shadowbanned || m.Author.Shadowbanned {
			return nil, nil
		}
		payload, err := marshalFrame(&jsrv1.ServerFrame{Payload: &jsrv1.ServerFrame_MessageUpdated{
			MessageUpdated: &jsrv1.MessageUpdated{Message: toProto(m, false)},
		}})
		if err != nil {
			return nil, err
		}
		events, err := h.events(1, natsub.ChannelMsg(m.ChannelID), payload)
		emitted = err == nil
		return events, err
	})
	if errors.Is(err, ErrNotFound) {
		notFound(w, "message not found")
		return
	}
	if err != nil {
		h.internal(w, r, "edit message", err)
		return
	}
	if emitted {
		h.signalOutbox()
	}
	h.writeProto(w, r, http.StatusOK, toProto(updated, true))
}

// ---------------------------------------------------------------------------
// DELETE /v1/messages/{id}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request, uid int64) {
	ctx := r.Context()
	msgID, ok := pathID(w, r)
	if !ok {
		return
	}
	var channelID int64
	if q := r.URL.Query().Get("channel_id"); q != "" {
		v, err := strconv.ParseInt(q, 10, 64)
		if err != nil || v <= 0 {
			badRequest(w, "channel_id must be a positive integer")
			return
		}
		channelID = v
	} else {
		var req jsrv1.DeleteMessageRequest
		if !h.readBody(w, r, &req) {
			return
		}
		if req.MessageId != 0 && req.MessageId != msgID {
			badRequest(w, "message_id does not match the URL")
			return
		}
		channelID = req.ChannelId
	}
	if channelID <= 0 {
		badRequest(w, "channel_id is required")
		return
	}

	acc, ok := h.access(w, r, channelID, uid)
	if !ok {
		return
	}
	rec, err := h.store.GetMessage(ctx, channelID, msgID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		h.internal(w, r, "load message", err)
		return
	}
	moderator := !acc.User.Shadowbanned && canModerate(acc.RoleBits)
	if err != nil || (!visibleTo(rec, uid) && !moderator) {
		notFound(w, "message not found")
		return
	}
	if rec.AuthorID != uid && !moderator {
		forbidden(w, "you cannot delete this message")
		return
	}
	if rec.Deleted() {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	var emitted bool
	_, _, err = h.store.DeleteMessage(ctx, channelID, msgID, func(m *Record) ([]OutboxEvent, error) {
		if acc.User.Shadowbanned || m.Author.Shadowbanned {
			return nil, nil
		}
		payload, err := marshalFrame(&jsrv1.ServerFrame{Payload: &jsrv1.ServerFrame_MessageDeleted{
			MessageDeleted: &jsrv1.MessageDeleted{ChannelId: m.ChannelID, MessageId: m.ID},
		}})
		if err != nil {
			return nil, err
		}
		events, err := h.events(1, natsub.ChannelMsg(m.ChannelID), payload)
		emitted = err == nil
		return events, err
	})
	if errors.Is(err, ErrNotFound) {
		notFound(w, "message not found")
		return
	}
	if err != nil {
		h.internal(w, r, "delete message", err)
		return
	}
	if emitted {
		h.signalOutbox()
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// PUT /v1/messages/{id}/reactions

func (h *Handler) toggleReaction(w http.ResponseWriter, r *http.Request, uid int64) {
	ctx := r.Context()
	msgID, ok := pathID(w, r)
	if !ok {
		return
	}
	var req jsrv1.ToggleReactionRequest
	if !h.readBody(w, r, &req) {
		return
	}
	if req.MessageId != 0 && req.MessageId != msgID {
		badRequest(w, "message_id does not match the URL")
		return
	}
	if req.ChannelId <= 0 {
		badRequest(w, "channel_id is required")
		return
	}
	if err := validateEmoji(req.Emoji); err != nil {
		badRequest(w, err.Error())
		return
	}

	acc, ok := h.access(w, r, req.ChannelId, uid)
	if !ok {
		return
	}
	if !canRead(acc.RoleBits) {
		forbidden(w, "you cannot read this channel")
		return
	}
	if h.muted(acc) {
		httpx.WriteError(w, http.StatusForbidden, CodeMuted, "you are muted in this community")
		return
	}
	if _, ok := h.message(w, r, req.ChannelId, msgID, uid); !ok {
		return
	}

	var emitted bool
	res, err := h.store.ToggleReaction(ctx, ReactionInput{
		ChannelID: req.ChannelId,
		MessageID: msgID,
		UserID:    uid,
		Emoji:     req.Emoji,
	}, MaxReactionEmojis, func(res ReactionResult) ([]OutboxEvent, error) {
		if acc.User.Shadowbanned {
			return nil, nil
		}
		payload, err := marshalFrame(&jsrv1.ServerFrame{Payload: &jsrv1.ServerFrame_ReactionUpdated{
			ReactionUpdated: reactionProto(res),
		}})
		if err != nil {
			return nil, err
		}
		events, err := h.events(1, natsub.ChannelMsg(res.ChannelID), payload)
		emitted = err == nil
		return events, err
	})
	switch {
	case errors.Is(err, ErrNotFound):
		notFound(w, "message not found")
		return
	case errors.Is(err, ErrTooManyReactions):
		badRequest(w, fmt.Sprintf("a message can have at most %d different reactions", MaxReactionEmojis))
		return
	case err != nil:
		h.internal(w, r, "toggle reaction", err)
		return
	}
	if emitted {
		h.signalOutbox()
	}
	h.writeProto(w, r, http.StatusOK, reactionProto(res))
}

func reactionProto(res ReactionResult) *jsrv1.ReactionUpdated {
	return &jsrv1.ReactionUpdated{
		ChannelId: res.ChannelID,
		MessageId: res.MessageID,
		Emoji:     res.Emoji,
		Count:     res.Count,
		UserId:    res.UserID,
		Added:     res.Added,
	}
}

// ---------------------------------------------------------------------------
// POST /v1/channels/{id}/read

func (h *Handler) ackRead(w http.ResponseWriter, r *http.Request, uid int64) {
	channelID, ok := pathID(w, r)
	if !ok {
		return
	}
	var req jsrv1.AckReadRequest
	if !h.readBody(w, r, &req) {
		return
	}
	if req.ChannelId != 0 && req.ChannelId != channelID {
		badRequest(w, "channel_id does not match the URL")
		return
	}
	if req.LastReadId < 0 {
		badRequest(w, "last_read_id must not be negative")
		return
	}
	acc, ok := h.access(w, r, channelID, uid)
	if !ok {
		return
	}
	if !canRead(acc.RoleBits) {
		forbidden(w, "you cannot read this channel")
		return
	}
	if err := h.store.AckRead(r.Context(), uid, channelID, req.LastReadId); err != nil {
		h.internal(w, r, "ack read", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// GET /v1/channels/{id}/history

func (h *Handler) history(w http.ResponseWriter, r *http.Request, uid int64) {
	channelID, ok := pathID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	var before int64
	if s := q.Get("before"); s != "" {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v <= 0 {
			badRequest(w, "before must be a positive message ID")
			return
		}
		before = v
	}
	limit := DefaultHistoryLimit
	if s := q.Get("limit"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 {
			badRequest(w, "limit must be a positive integer")
			return
		}
		limit = min(v, MaxHistoryLimit)
	}

	acc, ok := h.access(w, r, channelID, uid)
	if !ok {
		return
	}
	if !canRead(acc.RoleBits) {
		forbidden(w, "you cannot read this channel")
		return
	}
	recs, err := h.store.History(r.Context(), channelID, uid, before, limit+1)
	if err != nil {
		h.internal(w, r, "history", err)
		return
	}
	resp := &jsrv1.HistoryResponse{HasMore: len(recs) > limit}
	if resp.HasMore {
		recs = recs[:limit]
	}
	// Ascending ID order, like SyncChannelMessages. The next page is
	// ?before=<messages[0].id>.
	resp.Messages = make([]*jsrv1.Message, len(recs))
	for i, rec := range recs {
		resp.Messages[len(recs)-1-i] = toProto(rec, true)
	}
	h.writeProto(w, r, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------
// Shared helpers

// access loads the channel membership or writes 404/500.
func (h *Handler) access(w http.ResponseWriter, r *http.Request, channelID, uid int64) (Access, bool) {
	acc, err := h.store.ChannelAccess(r.Context(), channelID, uid)
	if errors.Is(err, ErrNotFound) {
		notFound(w, "channel not found")
		return Access{}, false
	}
	if err != nil {
		h.internal(w, r, "channel access", err)
		return Access{}, false
	}
	return acc, true
}

// message loads a live message the caller can see, or writes 404/500.
func (h *Handler) message(w http.ResponseWriter, r *http.Request, channelID, msgID, uid int64) (*Record, bool) {
	rec, err := h.store.GetMessage(r.Context(), channelID, msgID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		h.internal(w, r, "load message", err)
		return nil, false
	}
	if err != nil || rec.Deleted() || !visibleTo(rec, uid) {
		notFound(w, "message not found")
		return nil, false
	}
	return rec, true
}

func (h *Handler) muted(acc Access) bool {
	return !acc.MutedUntil.IsZero() && acc.MutedUntil.After(h.now())
}

// resolveMentions deduplicates the mentioned IDs, drops the author and keeps
// only members of the community, so pushes never reach outsiders.
func (h *Handler) resolveMentions(ctx context.Context, communityID, authorID int64, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[int64]struct{}, len(ids))
	candidates := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || id == authorID {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		candidates = append(candidates, id)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	members, err := h.store.FilterMembers(ctx, communityID, candidates)
	if err != nil || len(members) == 0 {
		return nil, err
	}
	return members, nil
}

// resolveAttachments checks the caller uploaded every attachment and fills in
// the server-recorded content type and size. It writes 400/500 on failure.
func (h *Handler) resolveAttachments(w http.ResponseWriter, r *http.Request, uid int64, atts []Attachment) bool {
	keys := make([]string, len(atts))
	for i, a := range atts {
		keys[i] = a.ObjectKey
	}
	owned, err := h.store.OwnedMedia(r.Context(), uid, keys)
	if err != nil {
		h.internal(w, r, "owned media", err)
		return false
	}
	for i := range atts {
		m, ok := owned[atts[i].ObjectKey]
		if !ok {
			badRequest(w, "attachment "+strconv.Quote(atts[i].ObjectKey)+" is not one of your uploads")
			return false
		}
		atts[i].ContentType = m.ContentType
		atts[i].SizeBytes = m.SizeBytes
	}
	return true
}

// events allocates n outbox rows that share subject and payload.
func (h *Handler) events(n int, subject string, payload []byte) ([]OutboxEvent, error) {
	out := make([]OutboxEvent, n)
	for i := range out {
		id, err := h.ids.Next()
		if err != nil {
			return nil, fmt.Errorf("generate outbox id: %w", err)
		}
		out[i] = OutboxEvent{ID: id, Subject: subject, Payload: payload}
	}
	return out, nil
}

// signalOutbox wakes the relay without ever blocking the request.
func (h *Handler) signalOutbox() {
	if h.wake == nil {
		return
	}
	select {
	case h.wake <- struct{}{}:
	default: // a wake-up is already pending
	}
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
		h.log.LogAttrs(r.Context(), slog.LevelWarn, "messages: write response",
			slog.String("request_id", httpx.RequestIDFrom(r.Context())),
			slog.String("error", err.Error()))
	}
}

func (h *Handler) internal(w http.ResponseWriter, r *http.Request, op string, err error) {
	if r.Context().Err() != nil {
		// Client went away; there is nobody to answer.
		return
	}
	h.log.LogAttrs(r.Context(), slog.LevelError, "messages: "+op,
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
// Permissions

// PermAdmin overrides individual bits, matching rbac.CanSendInChannel.
func canRead(bits uint64) bool {
	return rbac.Has(bits, rbac.PermRead) || rbac.Has(bits, rbac.PermAdmin)
}
func canUpload(bits uint64) bool {
	return rbac.Has(bits, rbac.PermUpload) || rbac.Has(bits, rbac.PermAdmin)
}
func canModerate(bits uint64) bool {
	return rbac.Has(bits, rbac.PermDeleteOthers) || rbac.Has(bits, rbac.PermAdmin)
}

// visibleTo hides shadowbanned authors' messages from everyone but the author.
func visibleTo(rec *Record, uid int64) bool {
	return !rec.Author.Shadowbanned || rec.AuthorID == uid
}

// ---------------------------------------------------------------------------
// Validation

func validateSend(req *jsrv1.SendMessageRequest) (uuid.UUID, []Attachment, error) {
	if req.ChannelId <= 0 {
		return uuid.Nil, nil, errors.New("channel_id is required")
	}
	nonce, err := uuid.Parse(req.ClientNonce)
	if err != nil || nonce == uuid.Nil {
		return uuid.Nil, nil, errors.New("client_nonce must be a UUID")
	}
	if req.ReplyToId < 0 {
		return uuid.Nil, nil, errors.New("reply_to_id must not be negative")
	}
	if err := validateBody(req.Body); err != nil {
		return uuid.Nil, nil, err
	}
	atts, err := validateAttachments(req.Attachments)
	if err != nil {
		return uuid.Nil, nil, err
	}
	if strings.TrimSpace(req.Body) == "" && len(atts) == 0 {
		return uuid.Nil, nil, errors.New("body must not be empty")
	}
	if len(req.Mentions) > MaxMentions {
		return uuid.Nil, nil, fmt.Errorf("at most %d mentions are allowed", MaxMentions)
	}
	return nonce, atts, nil
}

// validateBody checks what PostgreSQL would reject (invalid UTF-8, NUL) and
// the 4000-character limit (char_length counts code points, like runes).
func validateBody(body string) error {
	if !utf8.ValidString(body) {
		return errors.New("body must be valid UTF-8")
	}
	if strings.IndexByte(body, 0) >= 0 {
		return errors.New("body must not contain NUL characters")
	}
	if utf8.RuneCountInString(body) > MaxBodyRunes {
		return fmt.Errorf("body must be at most %d characters", MaxBodyRunes)
	}
	return nil
}

func validateAttachments(in []*jsrv1.Attachment) ([]Attachment, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > MaxAttachments {
		return nil, fmt.Errorf("at most %d attachments are allowed", MaxAttachments)
	}
	out := make([]Attachment, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, a := range in {
		key := a.GetObjectKey()
		if key == "" || len(key) > MaxObjectKeyBytes || !utf8.ValidString(key) {
			return nil, errors.New("attachment object_key is invalid")
		}
		if _, dup := seen[key]; dup {
			return nil, errors.New("duplicate attachment object_key")
		}
		seen[key] = struct{}{}
		if len(a.GetBlurhash()) > MaxBlurhashBytes || !utf8.ValidString(a.GetBlurhash()) {
			return nil, errors.New("attachment blurhash is invalid")
		}
		// url, content_type and size_bytes are not trusted from the client.
		out = append(out, Attachment{
			ObjectKey: key,
			Width:     a.GetWidth(),
			Height:    a.GetHeight(),
			Blurhash:  a.GetBlurhash(),
		})
	}
	return out, nil
}

func validateEmoji(e string) error {
	if e == "" || len(e) > MaxEmojiBytes || !utf8.ValidString(e) {
		return errors.New("emoji is invalid")
	}
	for _, r := range e {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return errors.New("emoji is invalid")
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Conversion

// toProto converts a record. forViewer keeps reacted_by_me; broadcast frames
// clear it because every recipient sees the same bytes.
func toProto(rec *Record, forViewer bool) *jsrv1.Message {
	m := &jsrv1.Message{
		Id:                  rec.ID,
		ChannelId:           rec.ChannelID,
		AuthorId:            rec.AuthorID,
		AuthorHandle:        rec.Author.Handle,
		AuthorDisplayName:   rec.Author.DisplayName,
		AuthorAvatarKey:     rec.Author.AvatarKey,
		AuthorVerifiedBadge: rec.Author.VerifiedBadge,
		ClientNonce:         rec.ClientNonce.String(),
		ReplyToId:           rec.ReplyToID,
		CreatedAtMs:         snowflake.ExtractTime(rec.ID).UnixMilli(),
	}
	if !rec.EditedAt.IsZero() {
		m.EditedAtMs = rec.EditedAt.UnixMilli()
	}
	if rec.Deleted() {
		m.Deleted = true // tombstone: content is withheld
		return m
	}
	m.Body = rec.Body
	m.Mentions = slices.Clone(rec.Mentions)
	for _, a := range rec.Attachments {
		m.Attachments = append(m.Attachments, &jsrv1.Attachment{
			ObjectKey:   a.ObjectKey,
			ContentType: a.ContentType,
			Width:       a.Width,
			Height:      a.Height,
			SizeBytes:   a.SizeBytes,
			Blurhash:    a.Blurhash,
		})
	}
	for _, rc := range rec.Reactions {
		m.Reactions = append(m.Reactions, &jsrv1.ReactionCount{
			Emoji:       rc.Emoji,
			Count:       rc.Count,
			ReactedByMe: forViewer && rc.ReactedBy,
		})
	}
	return m
}

func marshalFrame(f *jsrv1.ServerFrame) ([]byte, error) {
	b, err := proto.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("marshal server frame: %w", err)
	}
	return b, nil
}
