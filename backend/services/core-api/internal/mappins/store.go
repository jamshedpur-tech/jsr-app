package mappins

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/outbox"
)

// Store errors. Implementations return these (possibly wrapped) so handlers
// can map them to HTTP statuses.
var (
	// ErrNotFound means the user, channel or pin does not exist or is hidden
	// from the caller (the cases are indistinguishable to callers).
	ErrNotFound = errors.New("mappins: not found")
	// ErrOwnPin means the caller tried to vote on a pin they authored.
	ErrOwnPin = errors.New("mappins: cannot vote on your own pin")
	// ErrTooManyActive means the author already has CreateInput.MaxActive
	// live pins.
	ErrTooManyActive = errors.New("mappins: too many active pins")
	// ErrNotModerator means a TOLL_INFRA pin's author is not (or no longer)
	// a map moderator.
	ErrNotModerator = errors.New("mappins: map moderator required")
	// ErrChannelNotFound means the linked channel does not exist, is a voice
	// channel, or the author is not a member of its community.
	ErrChannelNotFound = errors.New("mappins: linked channel not found")
	// ErrChannelNoRead means the author cannot read the linked channel.
	ErrChannelNoRead = errors.New("mappins: linked channel not readable")
	// ErrChannelNotPublic means the linked channel's community is private.
	ErrChannelNotPublic = errors.New("mappins: linked channel not public")
)

// platformMapModerator is the users.platform_role bit for map moderators.
const platformMapModerator int16 = 1

// Viewer is the calling user's profile and moderation state.
type Viewer struct {
	ID            int64
	Handle        string
	DisplayName   string
	AvatarKey     string
	VerifiedBadge uint32
	Shadowbanned  bool
	PlatformRole  int16
}

// Moderator reports whether the viewer holds map moderator rights. A
// shadowbanned moderator has no moderator powers, matching messages.remove.
func (v Viewer) Moderator() bool {
	return !v.Shadowbanned && v.PlatformRole&platformMapModerator != 0
}

// Author returns the viewer's public profile as a pin author.
func (v Viewer) Author() Author {
	return Author{
		Handle:        v.Handle,
		DisplayName:   v.DisplayName,
		AvatarKey:     v.AvatarKey,
		VerifiedBadge: v.VerifiedBadge,
		Shadowbanned:  v.Shadowbanned,
	}
}

// Author is the public profile attached to a pin plus the moderation flag
// that controls fan-out.
type Author struct {
	Handle        string
	DisplayName   string
	AvatarKey     string
	VerifiedBadge uint32
	Shadowbanned  bool
}

// Pin is one map_pins row joined with its author, its public linked channel
// and the viewer's vote.
type Pin struct {
	ID          int64
	AuthorID    int64
	ClientNonce uuid.UUID
	Category    jsrv1.MapPinCategory
	Title       string
	Description string
	LatE6       int32
	LngE6       int32
	// LinkedChannelID, LinkedCommunityID and LinkedChannelName are zero
	// unless the linked channel belongs to a public community.
	LinkedChannelID   int64
	LinkedCommunityID int64
	LinkedChannelName string
	StartsAt          time.Time // zero when unset (EVENT only)
	ExpiresAt         time.Time // zero when permanent (TOLL_INFRA only)
	ConfirmCount      int32
	ClearCount        int32
	Version           int64
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         time.Time // zero while live
	RemovalReason     jsrv1.MapPinRemovalReason
	Author            Author
	MyVote            int32 // the viewer's vote: -1, 0 or +1
}

// Permanent reports whether the pin never expires (TOLL_INFRA).
func (p Pin) Permanent() bool { return p.ExpiresAt.IsZero() }

// Deleted reports whether the pin was removed (tombstone).
func (p Pin) Deleted() bool { return !p.DeletedAt.IsZero() }

// Expired reports whether a live, non-permanent pin is past its expiry.
func (p Pin) Expired(now time.Time) bool {
	return !p.ExpiresAt.IsZero() && !p.ExpiresAt.After(now)
}

// ChannelLink describes a channel a pin wants to link to and the caller's
// membership in its community.
type ChannelLink struct {
	ChannelID   int64
	CommunityID int64
	Name        string
	Public      bool
	RoleBits    uint64
}

// checkLink reports whether a pin may link to l: the author must be able to
// read the channel and its community must be public, because the pin (and the
// channel ID and name) is visible city-wide. Handlers call it as a fast
// pre-check; stores call it again inside the create transaction.
func checkLink(l ChannelLink) error {
	if !rbac.Has(l.RoleBits, rbac.PermRead) && !rbac.Has(l.RoleBits, rbac.PermAdmin) {
		return ErrChannelNoRead
	}
	if !l.Public {
		return ErrChannelNotPublic
	}
	return nil
}

// Removal is a pin removal announced to clients.
type Removal struct {
	PinID   int64
	Reason  jsrv1.MapPinRemovalReason
	Version int64
	// AuthorShadowbanned removals are never broadcast: nobody else saw the pin.
	AuthorShadowbanned bool
}

// EmitPin builds the outbox rows announcing a pin upsert. Stores call it
// inside the write transaction and insert whatever it returns; returning no
// rows is valid (shadowbanned authors).
type EmitPin func(*Pin) ([]outbox.Row, error)

// EmitRemovals builds the outbox rows announcing removals, in the same
// transaction as the removal itself.
type EmitRemovals func([]Removal) ([]outbox.Row, error)

// CreateInput is a validated new pin.
type CreateInput struct {
	// Pin is the new pin. Create re-reads the author and the linked channel
	// inside its transaction and overwrites Pin.Author and the Linked* fields
	// with what it found, so emit never sees stale authorization state.
	Pin *Pin
	// MaxActive caps the live pins of non-moderator authors, checked inside
	// the insert transaction under a per-author lock. Zero means unlimited.
	MaxActive int
}

// VoteInput is one +1/-1 vote.
type VoteInput struct {
	PinID int64
	Voter Viewer
	Value int32
}

// VoteResult is the state after a vote, as the voter sees it.
type VoteResult struct {
	Pin     *Pin // includes the voter's vote in MyVote
	Removed bool // the vote crowd-cleared the pin
	// Changed is false when the vote repeated the voter's current vote.
	Changed bool
}

// ListResult is a snapshot for GET /v1/map/pins.
type ListResult struct {
	// Pins are ordered by (UpdatedAt, ID) so a truncated page can resume
	// from the last pin's UpdatedAt.
	Pins    []*Pin
	Removed []Removal
	Full    bool      // since was 0 or older than TombstoneRetention
	DBNow   time.Time // snapshot time from the database clock
	// Truncated is true when more than MaxListPins pins matched and only the
	// first MaxListPins were returned; see nextSinceMs.
	Truncated bool
}

// Store is the persistence boundary of the map pins API. PGStore is the
// production implementation.
type Store interface {
	// Viewer loads the user's profile, or ErrNotFound.
	Viewer(ctx context.Context, userID int64) (Viewer, error)

	// FindByNonce returns the author's pin with that client nonce (live or
	// not), or ErrNotFound.
	FindByNonce(ctx context.Context, authorID int64, nonce uuid.UUID) (*Pin, error)

	// ChannelLink loads a non-voice channel together with the caller's
	// membership. It returns ErrNotFound when the channel does not exist, is
	// a voice channel, or the caller is not a member of its community.
	ChannelLink(ctx context.Context, channelID, userID int64) (ChannelLink, error)

	// Create inserts in.Pin and the rows returned by emit in one transaction.
	// When the author already has a pin with the same nonce it is returned
	// with created == false and emit is not called. Otherwise, inside the
	// transaction and with the rows locked against concurrent changes, it
	// re-reads the author (shadowban, moderator role) and the linked channel
	// (membership, read permission, public community): ErrNotFound when the
	// author is gone, ErrNotModerator for a TOLL_INFRA pin by a
	// non-moderator, ErrChannelNotFound, ErrChannelNoRead or
	// ErrChannelNotPublic for a link that is no longer allowed, and
	// ErrTooManyActive when a non-moderator author already has in.MaxActive
	// live pins.
	Create(ctx context.Context, in CreateInput, emit EmitPin) (pin *Pin, created bool, err error)

	// Get returns a pin (live, expired or deleted) with viewerID's vote, or
	// ErrNotFound. Visibility of shadowbanned authors is the caller's job.
	Get(ctx context.Context, pinID, viewerID int64) (*Pin, error)

	// List returns, in one repeatable-read snapshot, live pins updated after
	// sinceMs (all live pins when the result is Full) and removals after
	// sinceMs. Pins by shadowbanned authors are only included for the author.
	// At most MaxListPins pins are returned, ordered by (UpdatedAt, ID), with
	// Truncated set when more matched.
	List(ctx context.Context, viewerID, sinceMs int64) (ListResult, error)

	// Vote records in.Voter's vote and, unless the voter is shadowbanned,
	// updates counters, TTL and crowd-clear state with the rules in rules.go,
	// inserting emit's rows in the same transaction. A shadowbanned voter
	// whose stored vote is counted leaves the stored vote untouched (the
	// result only shows the new vote to them), so the stored row always
	// matches its contribution to the public counters. emit is only called
	// when the public state changed. Missing, removed or expired pins and
	// pins by other shadowbanned authors return ErrNotFound; the author's own
	// pin returns ErrOwnPin.
	Vote(ctx context.Context, in VoteInput, emit func(VoteResult) ([]outbox.Row, error)) (VoteResult, error)

	// Remove soft-deletes a live, unexpired pin with the given reason and
	// inserts emit's rows. removed is false (and emit is not called) when the
	// pin was already removed or expired.
	Remove(ctx context.Context, pinID int64, reason jsrv1.MapPinRemovalReason, emit EmitRemovals) (removed bool, err error)

	SweepStore
}

// SweepStore is the part of Store the expiry sweeper uses.
type SweepStore interface {
	// ExpireDue marks up to limit due pins as expired and inserts emit's rows
	// in the same transaction. It returns the number of pins expired, or 0
	// when another instance holds the sweeper lock.
	ExpireDue(ctx context.Context, limit int, emit EmitRemovals) (int, error)

	// PurgeTombstones hard-deletes up to limit pins removed more than
	// TombstoneRetention ago that have no open report.
	PurgeTombstones(ctx context.Context, limit int) (int, error)
}
