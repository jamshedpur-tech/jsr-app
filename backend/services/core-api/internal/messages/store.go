package messages

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Store errors. Implementations return these (possibly wrapped) so handlers
// can map them to HTTP statuses.
var (
	// ErrNotFound means the channel, membership or message does not exist.
	ErrNotFound = errors.New("messages: not found")
	// ErrTooManyReactions means a new emoji would exceed MaxReactionEmojis on
	// one message.
	ErrTooManyReactions = errors.New("messages: too many distinct reactions")
)

// Access describes a channel together with the caller's membership in the
// channel's community and the caller's own profile.
type Access struct {
	ChannelID     int64
	CommunityID   int64
	Kind          uint16 // channels.kind; see rbac.ChannelKind*
	SlowmodeSec   int
	LastMessageID int64
	RoleBits      uint64
	MutedUntil    time.Time // zero when not muted
	User          Author
}

// Author is the public profile attached to a message, plus the moderation
// flag that controls fan-out.
type Author struct {
	ID            int64
	Handle        string
	DisplayName   string
	AvatarKey     string
	VerifiedBadge uint32
	Shadowbanned  bool
}

// Attachment is the server-side record of one attachment. It is persisted in
// messages.attachments as a JSON array whose keys match the jsr.v1.Attachment
// proto field names, so both encoding/json and protojson can read it.
type Attachment struct {
	ObjectKey   string `json:"object_key"`
	ContentType string `json:"content_type,omitempty"`
	Width       uint32 `json:"width,omitempty"`
	Height      uint32 `json:"height,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	Blurhash    string `json:"blurhash,omitempty"`
}

// Media is an uploaded object owned by a user (media_objects row).
type Media struct {
	ObjectKey   string
	ContentType string
	SizeBytes   int64
}

// Reaction is the aggregated count of one emoji on a message.
type Reaction struct {
	Emoji     string
	Count     uint32
	ReactedBy bool // the viewer reacted with this emoji
}

// Record is a stored message with its author profile.
type Record struct {
	ID          int64
	ChannelID   int64
	AuthorID    int64
	ClientNonce uuid.UUID
	Body        string
	ReplyToID   int64
	Attachments []Attachment
	Mentions    []int64
	EditedAt    time.Time // zero when never edited
	DeletedAt   time.Time // zero when not deleted
	Author      Author
	Reactions   []Reaction
}

// Deleted reports whether the message is soft-deleted.
func (r *Record) Deleted() bool { return !r.DeletedAt.IsZero() }

// OutboxEvent is one event_outbox row written in the same transaction as the
// state change it announces.
type OutboxEvent struct {
	ID      int64
	Subject string
	Payload []byte
}

// EmitFunc builds the outbox events for a committed-to-be write. Stores call
// it inside the transaction, after the write succeeded, and insert whatever it
// returns. Returning no events is valid (shadowbanned authors).
type EmitFunc func(*Record) ([]OutboxEvent, error)

// CreateInput is a new message ready to insert.
type CreateInput struct {
	Message *Record
	// BumpChannel advances channels.last_message_id. False for shadowbanned
	// authors so other members never see an unread badge for a hidden message.
	BumpChannel bool
	// MentionCounters lists users whose read_states.mention_count is
	// incremented. Empty for shadowbanned authors.
	MentionCounters []int64
}

// EditInput replaces a message's body and mentions.
type EditInput struct {
	ChannelID int64
	MessageID int64
	AuthorID  int64
	Body      string
	Mentions  []int64
	ViewerID  int64 // for reacted_by_me in the returned record
}

// ReactionInput toggles one user's emoji on a message.
type ReactionInput struct {
	ChannelID int64
	MessageID int64
	UserID    int64
	Emoji     string
}

// ReactionResult is the state after a toggle.
type ReactionResult struct {
	ChannelID int64
	MessageID int64
	UserID    int64
	Emoji     string
	Added     bool   // true when the toggle added the reaction
	Count     uint32 // reactions with this emoji after the toggle
}

// Store is the persistence boundary of the messaging write path. PGStore is
// the production implementation.
type Store interface {
	// ChannelAccess loads the channel and the user's membership. It returns
	// ErrNotFound when the channel does not exist or the user is not a member
	// of its community (the two cases are indistinguishable to callers).
	ChannelAccess(ctx context.Context, channelID, userID int64) (Access, error)

	// FindByNonce returns the message identified by the idempotency key, or
	// ErrNotFound.
	FindByNonce(ctx context.Context, channelID, authorID int64, nonce uuid.UUID) (*Record, error)

	// GetMessage returns a message (deleted or not) with its author, or
	// ErrNotFound.
	GetMessage(ctx context.Context, channelID, messageID int64) (*Record, error)

	// FilterMembers returns the subset of userIDs that are members of the
	// community, in the input order.
	FilterMembers(ctx context.Context, communityID int64, userIDs []int64) ([]int64, error)

	// OwnedMedia returns the uploaded objects among keys that belong to
	// uploaderID, keyed by object key.
	OwnedMedia(ctx context.Context, uploaderID int64, keys []string) (map[string]Media, error)

	// CreateMessage atomically re-checks the idempotency key and, if it is
	// unused, inserts the message, advances channels.last_message_id (when
	// BumpChannel), moves the author's read state to the new message, bumps
	// mention counters and inserts the events returned by emit.
	//
	// When a message with the same (channel_id, author_id, client_nonce)
	// already exists it is returned with created == false and nothing is
	// written; emit is not called.
	CreateMessage(ctx context.Context, in CreateInput, emit EmitFunc) (rec *Record, created bool, err error)

	// EditMessage sets body, mentions and edited_at = now() on a live message
	// written by in.AuthorID and inserts emit's events in the same
	// transaction. It returns ErrNotFound if no such live message exists.
	EditMessage(ctx context.Context, in EditInput, emit EmitFunc) (*Record, error)

	// DeleteMessage soft-deletes a message (deleted_at = now()) and inserts
	// emit's events in the same transaction. deleted is false, and emit is
	// not called, when the message was already deleted. It returns
	// ErrNotFound when the message does not exist.
	DeleteMessage(ctx context.Context, channelID, messageID int64, emit EmitFunc) (rec *Record, deleted bool, err error)

	// ToggleReaction removes the user's reaction if present, otherwise adds
	// it, and inserts emit's events in the same transaction. Adding a new
	// distinct emoji beyond maxEmojis returns ErrTooManyReactions. The
	// message must exist and not be deleted (ErrNotFound).
	ToggleReaction(ctx context.Context, in ReactionInput, maxEmojis int, emit func(ReactionResult) ([]OutboxEvent, error)) (ReactionResult, error)

	// AckRead moves the user's read position forward to lastReadID (capped at
	// the channel's last message) and resets mention_count to zero.
	AckRead(ctx context.Context, userID, channelID, lastReadID int64) error

	// History returns up to limit messages with id < before (before == 0
	// means from the newest), newest first. Messages by shadowbanned authors
	// are only included for the author themself.
	History(ctx context.Context, channelID, viewerID, before int64, limit int) ([]*Record, error)
}
