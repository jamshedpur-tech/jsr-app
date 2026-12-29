package sync

import (
	"context"
	"errors"

	"google.golang.org/protobuf/proto"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
)

// Store errors. Handlers map them to HTTP statuses.
var (
	// ErrUserNotFound is returned by Store.Bootstrap when the caller's user
	// row does not exist (for example the account was deleted after the
	// token was issued).
	ErrUserNotFound = errors.New("sync: user not found")
	// ErrForbidden is returned by Store.Sync when the caller may not read at
	// least one requested channel. No messages are read in that case.
	ErrForbidden = errors.New("sync: channel not readable")
)

// Cursor is one channel's exclusive lower bound for delta sync.
type Cursor struct {
	ChannelID  int64
	LastSeenID int64
}

// PageLimits bounds the page Store.Sync returns for each channel.
type PageLimits struct {
	// Messages is the maximum number of messages per page.
	Messages int
	// Bytes is the per-page budget of protobuf-encoded message bytes,
	// reactions excluded. A page always takes its first message, so one
	// oversized message cannot stall a channel.
	Bytes int
}

// Store is the persistence boundary of the bootstrap and sync handlers.
// PGStore is the production implementation; tests use an in-memory fake.
type Store interface {
	// Bootstrap returns the caller's profile, joined communities and readable
	// channels with read state. ServerTimeMs is set by the handler.
	Bootstrap(ctx context.Context, userID int64) (*jsrv1.BootstrapResponse, error)
	// Sync authorizes and reads one delta-sync batch from a single
	// consistent snapshot, so a membership change cannot land between the
	// permission check and the read. It returns ErrForbidden unless userID
	// is a member with rbac.PermRead of every cursor's community. Otherwise
	// it returns one page per cursor, in cursor order, holding messages with
	// id > LastSeenID in ascending ID order cut at limits. HasMore reports
	// that more messages follow the last one; it is only set on pages with
	// at least one message. Messages are hydrated with author profile and
	// reactions (reacted_by_me relative to userID); deleted messages are
	// tombstones without content.
	Sync(ctx context.Context, userID int64, cursors []Cursor, limits PageLimits) ([]*jsrv1.SyncChannelMessages, error)
}

// pager assembles Store.Sync pages from messages offered in ascending ID
// order per channel, enforcing PageLimits. Stores feed every fetched row,
// including the lookahead row past limits.Messages that detects HasMore.
type pager struct {
	limits PageLimits
	pages  map[int64]*pageState
}

type pageState struct {
	page  *jsrv1.SyncChannelMessages
	bytes int
}

// newPager returns a pager and the pages it fills, one per cursor in cursor
// order. Cursor channel IDs must be unique.
func newPager(cursors []Cursor, limits PageLimits) (*pager, []*jsrv1.SyncChannelMessages) {
	p := &pager{limits: limits, pages: make(map[int64]*pageState, len(cursors))}
	out := make([]*jsrv1.SyncChannelMessages, len(cursors))
	for i, c := range cursors {
		out[i] = &jsrv1.SyncChannelMessages{ChannelId: c.ChannelID}
		p.pages[c.ChannelID] = &pageState{page: out[i]}
	}
	return p, out
}

// add offers the next message of its channel and reports whether the page
// kept it. Once a page is full, by count or by bytes, it only records that
// more messages follow.
func (p *pager) add(m *jsrv1.Message) bool {
	st := p.pages[m.GetChannelId()]
	if st == nil || st.page.HasMore {
		return false
	}
	size := proto.Size(m)
	n := len(st.page.Messages)
	if n >= p.limits.Messages || (n > 0 && st.bytes+size > p.limits.Bytes) {
		st.page.HasMore = true
		return false
	}
	st.page.Messages = append(st.page.Messages, m)
	st.bytes += size
	return true
}
