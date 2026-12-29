package messages

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

// fakeStore is an in-memory Store mirroring PGStore's transactional
// semantics: each write method runs under one lock (the "transaction"), calls
// emit only after its write succeeded and keeps emitted events only if the
// whole operation succeeds.
type fakeStore struct {
	mu sync.Mutex

	channels   map[int64]*fakeChannel
	members    map[[2]int64]*fakeMember // {community, user}
	users      map[int64]Author
	messages   map[int64]*Record
	reactions  []fakeReaction
	readStates map[[2]int64]*fakeReadState // {user, channel}
	media      map[string]fakeMedia
	outbox     []OutboxEvent

	now       func() time.Time
	createErr error // returned by CreateMessage before writing
	nonceHits int   // FindByNonce calls that found a message
	// staleNonceLookups makes the next N FindByNonce calls miss, simulating
	// a lookup that ran before a concurrent commit.
	staleNonceLookups int
}

type fakeChannel struct {
	ID, CommunityID int64
	Kind            uint16
	SlowmodeSec     int
	LastMessageID   int64
}

type fakeMember struct {
	RoleBits   uint64
	MutedUntil time.Time
}

type fakeReaction struct {
	ChannelID, MessageID, UserID int64
	Emoji                        string
}

type fakeReadState struct {
	LastReadID   int64
	MentionCount int
}

type fakeMedia struct {
	Media
	Uploader int64
}

func newFakeStore(now func() time.Time) *fakeStore {
	return &fakeStore{
		channels:   map[int64]*fakeChannel{},
		members:    map[[2]int64]*fakeMember{},
		users:      map[int64]Author{},
		messages:   map[int64]*Record{},
		readStates: map[[2]int64]*fakeReadState{},
		media:      map[string]fakeMedia{},
		now:        now,
	}
}

func (s *fakeStore) ChannelAccess(_ context.Context, channelID, userID int64) (Access, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.channels[channelID]
	if !ok {
		return Access{}, ErrNotFound
	}
	m, ok := s.members[[2]int64{c.CommunityID, userID}]
	if !ok {
		return Access{}, ErrNotFound
	}
	return Access{
		ChannelID:     c.ID,
		CommunityID:   c.CommunityID,
		Kind:          c.Kind,
		SlowmodeSec:   c.SlowmodeSec,
		LastMessageID: c.LastMessageID,
		RoleBits:      m.RoleBits,
		MutedUntil:    m.MutedUntil,
		User:          s.users[userID],
	}, nil
}

func (s *fakeStore) findByNonceLocked(channelID, authorID int64, nonce uuid.UUID) *Record {
	var best *Record
	for _, m := range s.messages {
		if m.ChannelID == channelID && m.AuthorID == authorID && m.ClientNonce == nonce {
			if best == nil || m.ID < best.ID {
				best = m
			}
		}
	}
	return best
}

func (s *fakeStore) FindByNonce(_ context.Context, channelID, authorID int64, nonce uuid.UUID) (*Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.staleNonceLookups > 0 {
		s.staleNonceLookups--
		return nil, ErrNotFound
	}
	m := s.findByNonceLocked(channelID, authorID, nonce)
	if m == nil {
		return nil, ErrNotFound
	}
	s.nonceHits++
	return s.viewLocked(m, authorID), nil
}

func (s *fakeStore) GetMessage(_ context.Context, channelID, messageID int64) (*Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.messages[messageID]
	if !ok || m.ChannelID != channelID {
		return nil, ErrNotFound
	}
	return s.viewLocked(m, 0), nil
}

func (s *fakeStore) FilterMembers(_ context.Context, communityID int64, userIDs []int64) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int64
	for _, id := range userIDs {
		if _, ok := s.members[[2]int64{communityID, id}]; ok {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *fakeStore) OwnedMedia(_ context.Context, uploaderID int64, keys []string) (map[string]Media, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]Media{}
	for _, k := range keys {
		if m, ok := s.media[k]; ok && m.Uploader == uploaderID {
			out[k] = m.Media
		}
	}
	return out, nil
}

func (s *fakeStore) CreateMessage(_ context.Context, in CreateInput, emit EmitFunc) (*Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.createErr != nil {
		return nil, false, s.createErr
	}
	m := in.Message
	if existing := s.findByNonceLocked(m.ChannelID, m.AuthorID, m.ClientNonce); existing != nil {
		return s.viewLocked(existing, m.AuthorID), false, nil
	}
	if utf8Len(m.Body) > MaxBodyRunes {
		return nil, false, errors.New("check constraint violated")
	}
	stored := cloneRecord(m)
	stored.Reactions = nil
	s.messages[m.ID] = stored
	if in.BumpChannel {
		c := s.channels[m.ChannelID]
		c.LastMessageID = max(c.LastMessageID, m.ID)
	}
	rs := s.readStateLocked(m.AuthorID, m.ChannelID)
	rs.LastReadID = max(rs.LastReadID, m.ID)
	for _, uid := range in.MentionCounters {
		s.readStateLocked(uid, m.ChannelID).MentionCount++
	}
	events, err := emit(cloneRecord(m))
	if err != nil {
		delete(s.messages, m.ID) // roll back
		return nil, false, err
	}
	s.outbox = append(s.outbox, events...)
	return m, true, nil
}

func (s *fakeStore) EditMessage(_ context.Context, in EditInput, emit EmitFunc) (*Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.messages[in.MessageID]
	if !ok || m.ChannelID != in.ChannelID || m.AuthorID != in.AuthorID || m.Deleted() {
		return nil, ErrNotFound
	}
	m.Body = in.Body
	m.Mentions = slices.Clone(in.Mentions)
	m.EditedAt = s.now()
	view := s.viewLocked(m, in.ViewerID)
	events, err := emit(view)
	if err != nil {
		return nil, err
	}
	s.outbox = append(s.outbox, events...)
	return view, nil
}

func (s *fakeStore) DeleteMessage(_ context.Context, channelID, messageID int64, emit EmitFunc) (*Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.messages[messageID]
	if !ok || m.ChannelID != channelID {
		return nil, false, ErrNotFound
	}
	if m.Deleted() {
		return s.viewLocked(m, 0), false, nil
	}
	m.DeletedAt = s.now()
	view := s.viewLocked(m, 0)
	events, err := emit(view)
	if err != nil {
		return nil, false, err
	}
	s.outbox = append(s.outbox, events...)
	return view, true, nil
}

func (s *fakeStore) ToggleReaction(_ context.Context, in ReactionInput, maxEmojis int, emit func(ReactionResult) ([]OutboxEvent, error)) (ReactionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.messages[in.MessageID]
	if !ok || m.ChannelID != in.ChannelID || m.Deleted() {
		return ReactionResult{}, ErrNotFound
	}
	res := ReactionResult{ChannelID: in.ChannelID, MessageID: in.MessageID, UserID: in.UserID, Emoji: in.Emoji}
	key := fakeReaction{in.ChannelID, in.MessageID, in.UserID, in.Emoji}
	if i := slices.Index(s.reactions, key); i >= 0 {
		s.reactions = slices.Delete(s.reactions, i, i+1)
	} else {
		distinct := map[string]bool{}
		for _, r := range s.reactions {
			if r.ChannelID == in.ChannelID && r.MessageID == in.MessageID &&
				(r.UserID == in.UserID || !s.users[r.UserID].Shadowbanned) {
				distinct[r.Emoji] = true
			}
		}
		if !distinct[in.Emoji] && len(distinct) >= maxEmojis {
			return ReactionResult{}, ErrTooManyReactions
		}
		s.reactions = append(s.reactions, key)
		res.Added = true
	}
	for _, r := range s.reactions {
		if r.ChannelID == in.ChannelID && r.MessageID == in.MessageID && r.Emoji == in.Emoji &&
			(r.UserID == in.UserID || !s.users[r.UserID].Shadowbanned) {
			res.Count++
		}
	}
	events, err := emit(res)
	if err != nil {
		return ReactionResult{}, err
	}
	s.outbox = append(s.outbox, events...)
	return res, nil
}

func (s *fakeStore) AckRead(_ context.Context, userID, channelID, lastReadID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.channels[channelID]
	if !ok {
		return nil
	}
	rs := s.readStateLocked(userID, channelID)
	rs.LastReadID = max(rs.LastReadID, min(lastReadID, c.LastMessageID))
	rs.MentionCount = 0
	return nil
}

func (s *fakeStore) History(_ context.Context, channelID, viewerID, before int64, limit int) ([]*Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Record
	for _, m := range s.messages {
		if m.ChannelID != channelID || (before > 0 && m.ID >= before) {
			continue
		}
		if s.users[m.AuthorID].Shadowbanned && m.AuthorID != viewerID {
			continue
		}
		out = append(out, s.viewLocked(m, viewerID))
	}
	slices.SortFunc(out, func(a, b *Record) int { return int(b.ID - a.ID) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// viewLocked returns a copy of m with author profile and reactions.
func (s *fakeStore) viewLocked(m *Record, viewerID int64) *Record {
	r := cloneRecord(m)
	r.Author = s.users[m.AuthorID]
	r.Reactions = nil
	idx := map[string]int{}
	for _, rc := range s.reactions {
		if rc.ChannelID != m.ChannelID || rc.MessageID != m.ID {
			continue
		}
		if s.users[rc.UserID].Shadowbanned && rc.UserID != viewerID {
			continue
		}
		i, ok := idx[rc.Emoji]
		if !ok {
			i = len(r.Reactions)
			idx[rc.Emoji] = i
			r.Reactions = append(r.Reactions, Reaction{Emoji: rc.Emoji})
		}
		r.Reactions[i].Count++
		if rc.UserID == viewerID {
			r.Reactions[i].ReactedBy = true
		}
	}
	return r
}

func (s *fakeStore) readStateLocked(userID, channelID int64) *fakeReadState {
	k := [2]int64{userID, channelID}
	rs, ok := s.readStates[k]
	if !ok {
		rs = &fakeReadState{}
		s.readStates[k] = rs
	}
	return rs
}

// --- test accessors

func (s *fakeStore) outboxEvents() []OutboxEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.outbox)
}

func (s *fakeStore) messageCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *fakeStore) stored(id int64) *Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, ok := s.messages[id]; ok {
		return cloneRecord(m)
	}
	return nil
}

func (s *fakeStore) readState(userID, channelID int64) fakeReadState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rs, ok := s.readStates[[2]int64{userID, channelID}]; ok {
		return *rs
	}
	return fakeReadState{}
}

func (s *fakeStore) lastMessageID(channelID int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.channels[channelID].LastMessageID
}

func cloneRecord(m *Record) *Record {
	c := *m
	c.Attachments = slices.Clone(m.Attachments)
	c.Mentions = slices.Clone(m.Mentions)
	c.Reactions = slices.Clone(m.Reactions)
	return &c
}

func utf8Len(s string) int { return len([]rune(s)) }
