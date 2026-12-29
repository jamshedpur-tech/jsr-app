package mappins

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/outbox"
)

// fakeStore is an in-memory Store mirroring PGStore: each write runs under
// one lock (the "transaction"), applies the same rules.go functions, calls
// emit after the write succeeded and keeps the rows only if everything
// succeeded.
type fakeStore struct {
	mu sync.Mutex

	now    func() time.Time
	users  map[int64]Viewer
	links  map[[2]int64]ChannelLink // {channel, user}
	pins   map[int64]*Pin
	votes  map[[2]int64]fakeVote // {pin, user}
	outbox []outbox.Row

	expireCalls int
	purged      []int64
	openReports map[int64]bool

	// beforeCreate runs at the start of Create's "transaction" (lock held),
	// simulating a change committed between the handler's pre-checks and
	// the store transaction.
	beforeCreate func(s *fakeStore)
}

type fakeVote struct {
	Value   int32
	Counted bool
}

func newFakeStore(now func() time.Time) *fakeStore {
	return &fakeStore{
		now:         now,
		users:       map[int64]Viewer{},
		links:       map[[2]int64]ChannelLink{},
		pins:        map[int64]*Pin{},
		votes:       map[[2]int64]fakeVote{},
		openReports: map[int64]bool{},
	}
}

// view copies a stored pin for viewerID.
func (s *fakeStore) view(p *Pin, viewerID int64) *Pin {
	c := *p
	c.Author = s.users[p.AuthorID].Author()
	c.MyVote = s.votes[[2]int64{p.ID, viewerID}].Value
	return &c
}

func (s *fakeStore) live(p *Pin) bool { return !p.Deleted() && !p.Expired(s.now()) }

func (s *fakeStore) visible(p *Pin, viewerID int64) bool {
	return p.AuthorID == viewerID || !s.users[p.AuthorID].Shadowbanned
}

func (s *fakeStore) Viewer(_ context.Context, userID int64) (Viewer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.users[userID]
	if !ok {
		return Viewer{}, ErrNotFound
	}
	return v, nil
}

func (s *fakeStore) findByNonceLocked(authorID int64, nonce uuid.UUID) *Pin {
	for _, p := range s.pins {
		if p.AuthorID == authorID && p.ClientNonce == nonce {
			return p
		}
	}
	return nil
}

func (s *fakeStore) FindByNonce(_ context.Context, authorID int64, nonce uuid.UUID) (*Pin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.findByNonceLocked(authorID, nonce); p != nil {
		return s.view(p, authorID), nil
	}
	return nil, ErrNotFound
}

func (s *fakeStore) ChannelLink(_ context.Context, channelID, userID int64) (ChannelLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.links[[2]int64{channelID, userID}]
	if !ok {
		return ChannelLink{}, ErrNotFound
	}
	return l, nil
}

func (s *fakeStore) commit(build func() ([]outbox.Row, error)) error {
	rows, err := build()
	if err != nil {
		return err
	}
	s.outbox = append(s.outbox, rows...)
	return nil
}

func (s *fakeStore) Create(_ context.Context, in CreateInput, emit EmitPin) (*Pin, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.beforeCreate != nil {
		s.beforeCreate(s)
	}
	p := in.Pin
	if e := s.findByNonceLocked(p.AuthorID, p.ClientNonce); e != nil {
		return s.view(e, p.AuthorID), false, nil
	}
	author, ok := s.users[p.AuthorID]
	if !ok {
		return nil, false, ErrNotFound
	}
	if p.Category == jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TOLL_INFRA && !author.Moderator() {
		return nil, false, ErrNotModerator
	}
	if p.LinkedChannelID != 0 {
		l, ok := s.links[[2]int64{p.LinkedChannelID, p.AuthorID}]
		if !ok {
			return nil, false, ErrChannelNotFound
		}
		if err := checkLink(l); err != nil {
			return nil, false, err
		}
		p.LinkedCommunityID, p.LinkedChannelName = l.CommunityID, l.Name
	}
	if in.MaxActive > 0 && !author.Moderator() {
		n := 0
		for _, q := range s.pins {
			if q.AuthorID == p.AuthorID && s.live(q) {
				n++
			}
		}
		if n >= in.MaxActive {
			return nil, false, ErrTooManyActive
		}
	}
	stored := *p
	stored.CreatedAt, stored.UpdatedAt, stored.Version = s.now(), s.now(), 1
	out := s.view(&stored, p.AuthorID)
	if err := s.commit(func() ([]outbox.Row, error) { return emit(out) }); err != nil {
		return nil, false, err
	}
	s.pins[p.ID] = &stored
	return out, true, nil
}

func (s *fakeStore) Get(_ context.Context, pinID, viewerID int64) (*Pin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pins[pinID]
	if !ok {
		return nil, ErrNotFound
	}
	return s.view(p, viewerID), nil
}

func (s *fakeStore) List(_ context.Context, viewerID, sinceMs int64) (ListResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	res := ListResult{DBNow: now, Full: sinceMs == 0 || sinceMs < now.Add(-TombstoneRetention).UnixMilli()}
	since := time.UnixMilli(sinceMs)
	for _, p := range s.pins {
		if !s.visible(p, viewerID) {
			continue
		}
		switch {
		case s.live(p):
			if res.Full || p.UpdatedAt.After(since) {
				res.Pins = append(res.Pins, s.view(p, viewerID))
			}
		case res.Full:
		case p.Deleted() && p.UpdatedAt.After(since):
			res.Removed = append(res.Removed, Removal{PinID: p.ID, Reason: p.RemovalReason, Version: p.Version})
		case !p.Deleted() && p.ExpiresAt.After(since):
			res.Removed = append(res.Removed, Removal{PinID: p.ID, Reason: jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED, Version: p.Version})
		}
	}
	slices.SortFunc(res.Pins, func(a, b *Pin) int {
		if c := a.UpdatedAt.Compare(b.UpdatedAt); c != 0 {
			return c
		}
		return int(a.ID - b.ID)
	})
	slices.SortFunc(res.Removed, func(a, b Removal) int { return int(a.PinID - b.PinID) })
	if len(res.Pins) > MaxListPins {
		res.Pins, res.Truncated = res.Pins[:MaxListPins], true
	}
	return res, nil
}

func (s *fakeStore) Vote(_ context.Context, in VoteInput, emit func(VoteResult) ([]outbox.Row, error)) (VoteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pins[in.PinID]
	if !ok || !s.live(p) {
		return VoteResult{}, ErrNotFound
	}
	if p.AuthorID == in.Voter.ID {
		return VoteResult{}, ErrOwnPin
	}
	if s.users[p.AuthorID].Shadowbanned {
		return VoteResult{}, ErrNotFound
	}
	key := [2]int64{in.PinID, in.Voter.ID}
	prev, hadVote := s.votes[key]
	counted := !in.Voter.Shadowbanned
	if hadVote && prev.Value == in.Value && (prev.Counted || !counted) {
		out := s.view(p, in.Voter.ID)
		if !prev.Counted {
			addOwnVote(out, in.Value)
		}
		return VoteResult{Pin: out}, nil
	}
	if !counted && hadVote && prev.Counted {
		out := s.view(p, in.Voter.ID)
		showOwnVote(out, prev.Value, in.Value)
		return VoteResult{Pin: out, Changed: true}, nil
	}
	s.votes[key] = fakeVote{Value: in.Value, Counted: counted}
	if !counted {
		out := s.view(p, in.Voter.ID)
		addOwnVote(out, in.Value)
		return VoteResult{Pin: out, Changed: true}, nil
	}
	dConfirm, dClear := voteDeltas(prev.Value, prev.Counted, in.Value, true)
	o := applyVote(voteState{Category: p.Category, ConfirmCount: p.ConfirmCount, ClearCount: p.ClearCount,
		ExpiresAt: p.ExpiresAt, CreatedAt: p.CreatedAt}, dConfirm, dClear, extendsTTL(hadVote, in.Value, true))
	next := *p
	next.ConfirmCount, next.ClearCount, next.ExpiresAt = o.ConfirmCount, o.ClearCount, o.ExpiresAt
	if o.Cleared {
		next.DeletedAt = s.now()
		next.RemovalReason = jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_CROWD_CLEARED
	}
	next.Version++
	next.UpdatedAt = s.now()
	res := VoteResult{Pin: s.view(&next, in.Voter.ID), Removed: o.Cleared, Changed: true}
	if err := s.commit(func() ([]outbox.Row, error) { return emit(res) }); err != nil {
		s.votes[key] = prev
		if !hadVote {
			delete(s.votes, key)
		}
		return VoteResult{}, err
	}
	*p = next
	return res, nil
}

func (s *fakeStore) Remove(_ context.Context, pinID int64, reason jsrv1.MapPinRemovalReason, emit EmitRemovals) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pins[pinID]
	if !ok || !s.live(p) {
		return false, nil
	}
	rm := Removal{PinID: pinID, Reason: reason, Version: p.Version + 1, AuthorShadowbanned: s.users[p.AuthorID].Shadowbanned}
	if err := s.commit(func() ([]outbox.Row, error) { return emit([]Removal{rm}) }); err != nil {
		return false, err
	}
	p.DeletedAt, p.RemovalReason, p.Version, p.UpdatedAt = s.now(), reason, rm.Version, s.now()
	return true, nil
}

func (s *fakeStore) ExpireDue(_ context.Context, limit int, emit EmitRemovals) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireCalls++
	var due []*Pin
	for _, p := range s.pins {
		if !p.Deleted() && p.Expired(s.now()) {
			due = append(due, p)
		}
	}
	slices.SortFunc(due, func(a, b *Pin) int {
		if c := a.ExpiresAt.Compare(b.ExpiresAt); c != 0 {
			return c
		}
		return int(a.ID - b.ID)
	})
	due = due[:min(limit, len(due))]
	if len(due) == 0 {
		return 0, nil
	}
	rms := make([]Removal, len(due))
	for i, p := range due {
		rms[i] = Removal{PinID: p.ID, Reason: jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED,
			Version: p.Version + 1, AuthorShadowbanned: s.users[p.AuthorID].Shadowbanned}
	}
	if err := s.commit(func() ([]outbox.Row, error) { return emit(rms) }); err != nil {
		return 0, err
	}
	for _, p := range due {
		p.DeletedAt, p.RemovalReason, p.Version, p.UpdatedAt = s.now(), jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED, p.Version+1, s.now()
	}
	return len(due), nil
}

func (s *fakeStore) PurgeTombstones(_ context.Context, limit int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, p := range s.pins {
		if n == limit {
			break
		}
		if p.Deleted() && p.DeletedAt.Before(s.now().Add(-TombstoneRetention)) && !s.openReports[id] {
			delete(s.pins, id)
			s.purged = append(s.purged, id)
			n++
		}
	}
	return n, nil
}

var _ Store = (*fakeStore)(nil)

var errBoom = errors.New("boom")
