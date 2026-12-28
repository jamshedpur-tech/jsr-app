package communities

import (
	"context"
	"errors"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
)

// Store errors. Handlers map them to HTTP statuses.
var (
	ErrNotFound        = errors.New("communities: not found")
	ErrNotMember       = errors.New("communities: caller is not a member")
	ErrSlugTaken       = errors.New("communities: slug already taken")
	ErrInviteCodeTaken = errors.New("communities: invite code collision")
)

// Store is the persistence boundary of the communities handlers. PGStore is
// the production implementation; tests use an in-memory fake.
type Store interface {
	// Discover lists public communities matching f. Invite codes are not
	// returned.
	Discover(ctx context.Context, f DiscoverFilter) ([]*jsrv1.Community, error)
	// CreateCommunity atomically inserts the community, its default channel
	// and the owner's membership. It returns ErrSlugTaken or
	// ErrInviteCodeTaken on unique violations.
	CreateCommunity(ctx context.Context, c NewCommunity) (*jsrv1.Community, error)
	// Join adds userID to the community selected by t with roleBits. An
	// existing membership is left unchanged. It returns ErrNotFound when no
	// joinable community matches.
	Join(ctx context.Context, t JoinTarget, userID int64, roleBits uint64) (*jsrv1.Community, error)
	// MemberRoleBits returns the caller's role bits in communityID, or
	// ErrNotMember.
	MemberRoleBits(ctx context.Context, communityID, userID int64) (uint64, error)
	// CreateChannel inserts a channel. A zero Position appends it after the
	// community's last channel.
	CreateChannel(ctx context.Context, c NewChannel) (*jsrv1.Channel, error)
	// Members lists up to limit members of communityID, highest role first.
	// Online is always false; presence is filled in by the handler.
	Members(ctx context.Context, communityID int64, limit int) ([]*jsrv1.CommunityMember, error)
}

// DiscoverFilter narrows GET /v1/communities/discover.
type DiscoverFilter struct {
	Query    string // case-insensitive substring of name, slug or description
	Category string // exact category match
	Limit    int
}

// NewCommunity holds a validated community to insert.
type NewCommunity struct {
	ID            int64
	OwnerID       int64
	Slug          string
	Name          string
	Description   string
	IconKey       string
	Category      string
	IsPublic      bool
	InviteCode    string
	OwnerRoleBits uint64
	// DefaultChannel is created in the same transaction. Its CommunityID is
	// set by the store.
	DefaultChannel NewChannel
}

// NewChannel holds a validated channel to insert. Kind is the SQL value.
type NewChannel struct {
	ID          int64
	CommunityID int64
	Name        string
	Topic       string
	Kind        int16
	SlowmodeSec int16
	Position    int16
}

// JoinTarget selects the community to join. Exactly one field is set.
type JoinTarget struct {
	// CommunityID joins a public community by ID.
	CommunityID int64
	// Code is an invite code (any community) or the slug of a public
	// community. Invite codes win when both match.
	Code string
}
