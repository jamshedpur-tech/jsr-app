package sync

import (
	"context"
	"errors"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
)

// ErrUserNotFound is returned by Store.Bootstrap when the caller's user row
// does not exist (for example the account was deleted after the token was
// issued).
var ErrUserNotFound = errors.New("sync: user not found")

// Cursor is one channel's exclusive lower bound for delta sync.
type Cursor struct {
	ChannelID  int64
	LastSeenID int64
}

// Store is the persistence boundary of the bootstrap and sync handlers.
// PGStore is the production implementation; tests use an in-memory fake.
type Store interface {
	// Bootstrap returns the caller's profile, joined communities and readable
	// channels with read state. ServerTimeMs is set by the handler.
	Bootstrap(ctx context.Context, userID int64) (*jsrv1.BootstrapResponse, error)
	// ReadableChannels returns the subset of channelIDs the caller may read:
	// channels of communities they are a member of with rbac.PermRead.
	ReadableChannels(ctx context.Context, userID int64, channelIDs []int64) ([]int64, error)
	// MessagesAfter returns, per cursor channel, at most limit messages with
	// id > LastSeenID in ascending ID order, hydrated with author profile and
	// reactions (reacted_by_me relative to userID). Deleted messages are
	// returned as tombstones without content. Channels with no new messages
	// may be absent from the map.
	MessagesAfter(ctx context.Context, userID int64, cursors []Cursor, limit int) (map[int64][]*jsrv1.Message, error)
}
