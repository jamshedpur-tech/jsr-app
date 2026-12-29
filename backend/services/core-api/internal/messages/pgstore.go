package messages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// DB is the subset of *pgxpool.Pool the store uses.
type DB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// querier is implemented by both DB and pgx.Tx.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PGStore implements Store on PostgreSQL.
type PGStore struct {
	db DB
}

// NewPGStore returns a Store backed by db (normally a *pgxpool.Pool).
func NewPGStore(db DB) *PGStore {
	if db == nil {
		panic("messages: NewPGStore requires a DB")
	}
	return &PGStore{db: db}
}

var _ Store = (*PGStore)(nil)

const channelAccessSQL = `
SELECT c.community_id, c.kind, c.slowmode_sec, c.last_message_id,
       ms.role_bits, ms.muted_until,
       u.handle, u.display_name, COALESCE(u.avatar_key, ''), u.verified_badge, u.is_shadowbanned
FROM channels c
JOIN memberships ms ON ms.community_id = c.community_id AND ms.user_id = $2
JOIN users u ON u.id = ms.user_id
WHERE c.id = $1`

// ChannelAccess implements Store.
func (s *PGStore) ChannelAccess(ctx context.Context, channelID, userID int64) (Access, error) {
	a := Access{ChannelID: channelID, User: Author{ID: userID}}
	var (
		kind, slowmode, badge int16
		roleBits              int64
		muted                 pgtype.Timestamptz
	)
	err := s.db.QueryRow(ctx, channelAccessSQL, channelID, userID).Scan(
		&a.CommunityID, &kind, &slowmode, &a.LastMessageID,
		&roleBits, &muted,
		&a.User.Handle, &a.User.DisplayName, &a.User.AvatarKey, &badge, &a.User.Shadowbanned,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Access{}, ErrNotFound
	}
	if err != nil {
		return Access{}, fmt.Errorf("messages: channel access: %w", err)
	}
	a.Kind = uint16(kind)
	a.SlowmodeSec = int(slowmode)
	a.RoleBits = uint64(roleBits)
	a.User.VerifiedBadge = uint32(uint16(badge))
	if muted.Valid {
		a.MutedUntil = muted.Time
	}
	return a, nil
}

// recordColumns is the select list scanned by scanRecord.
const recordColumns = `
m.id, m.channel_id, m.author_id, m.client_nonce, m.body, COALESCE(m.reply_to_id, 0),
m.attachments, COALESCE(m.mentions, '{}'::bigint[]), m.edited_at, m.deleted_at,
COALESCE(u.handle, ''), COALESCE(u.display_name, ''), COALESCE(u.avatar_key, ''),
COALESCE(u.verified_badge, 0), COALESCE(u.is_shadowbanned, FALSE)`

const recordFrom = ` FROM messages m LEFT JOIN users u ON u.id = m.author_id `

func scanRecord(row pgx.Row) (*Record, error) {
	var (
		r               Record
		nonce           pgtype.UUID
		attachments     []byte
		edited, deleted pgtype.Timestamptz
		badge           int16
	)
	if err := row.Scan(
		&r.ID, &r.ChannelID, &r.AuthorID, &nonce, &r.Body, &r.ReplyToID,
		&attachments, &r.Mentions, &edited, &deleted,
		&r.Author.Handle, &r.Author.DisplayName, &r.Author.AvatarKey, &badge, &r.Author.Shadowbanned,
	); err != nil {
		return nil, err
	}
	r.Author.ID = r.AuthorID
	r.Author.VerifiedBadge = uint32(uint16(badge))
	r.ClientNonce = uuid.UUID(nonce.Bytes)
	if edited.Valid {
		r.EditedAt = edited.Time
	}
	if deleted.Valid {
		r.DeletedAt = deleted.Time
	}
	if len(attachments) > 0 {
		if err := json.Unmarshal(attachments, &r.Attachments); err != nil {
			return nil, fmt.Errorf("decode attachments of message %d: %w", r.ID, err)
		}
	}
	return &r, nil
}

// getRecord loads one message without reactions; ErrNotFound when absent.
func getRecord(ctx context.Context, q querier, where string, args ...any) (*Record, error) {
	rec, err := scanRecord(q.QueryRow(ctx, "SELECT"+recordColumns+recordFrom+where, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("messages: load message: %w", err)
	}
	return rec, nil
}

const (
	whereByNonce = `WHERE m.channel_id = $1 AND m.author_id = $2 AND m.client_nonce = $3 ORDER BY m.id LIMIT 1`
	whereByID    = `WHERE m.channel_id = $1 AND m.id = $2`
)

// FindByNonce implements Store.
func (s *PGStore) FindByNonce(ctx context.Context, channelID, authorID int64, nonce uuid.UUID) (*Record, error) {
	rec, err := getRecord(ctx, s.db, whereByNonce, channelID, authorID, pgUUID(nonce))
	if err != nil {
		return nil, err
	}
	if err := loadReactions(ctx, s.db, channelID, authorID, []*Record{rec}); err != nil {
		return nil, err
	}
	return rec, nil
}

// GetMessage implements Store.
func (s *PGStore) GetMessage(ctx context.Context, channelID, messageID int64) (*Record, error) {
	return getRecord(ctx, s.db, whereByID, channelID, messageID)
}

// FilterMembers implements Store.
func (s *PGStore) FilterMembers(ctx context.Context, communityID int64, userIDs []int64) ([]int64, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx,
		`SELECT user_id FROM memberships WHERE community_id = $1 AND user_id = ANY($2)`,
		communityID, userIDs)
	if err != nil {
		return nil, fmt.Errorf("messages: filter members: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("messages: filter members: %w", err)
	}
	set := make(map[int64]struct{}, len(found))
	for _, id := range found {
		set[id] = struct{}{}
	}
	out := make([]int64, 0, len(found))
	for _, id := range userIDs {
		if _, ok := set[id]; ok {
			out = append(out, id)
		}
	}
	return out, nil
}

// OwnedMedia implements Store.
func (s *PGStore) OwnedMedia(ctx context.Context, uploaderID int64, keys []string) (map[string]Media, error) {
	out := make(map[string]Media, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx,
		`SELECT object_key, content_type, size_bytes FROM media_objects WHERE uploader_id = $1 AND object_key = ANY($2)`,
		uploaderID, keys)
	if err != nil {
		return nil, fmt.Errorf("messages: owned media: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m Media
		if err := rows.Scan(&m.ObjectKey, &m.ContentType, &m.SizeBytes); err != nil {
			return nil, fmt.Errorf("messages: owned media: %w", err)
		}
		out[m.ObjectKey] = m
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("messages: owned media: %w", err)
	}
	return out, nil
}

// CreateMessage implements Store.
func (s *PGStore) CreateMessage(ctx context.Context, in CreateInput, emit EmitFunc) (*Record, bool, error) {
	m := in.Message
	var (
		existing *Record
		created  bool
	)
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// The idempotency index includes the partition key (id), so it cannot
		// enforce uniqueness of the nonce on its own. A transaction-scoped
		// advisory lock on the key serializes concurrent retries; the loser
		// then sees the winner's row below. Hash collisions only serialize
		// unrelated sends for the duration of one short transaction.
		lockKey := fmt.Sprintf("msg-nonce:%d:%d:%s", m.ChannelID, m.AuthorID, m.ClientNonce)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
			return fmt.Errorf("lock idempotency key: %w", err)
		}
		rec, err := getRecord(ctx, tx, whereByNonce, m.ChannelID, m.AuthorID, pgUUID(m.ClientNonce))
		switch {
		case err == nil:
			existing = rec
			return loadReactions(ctx, tx, m.ChannelID, m.AuthorID, []*Record{rec})
		case !errors.Is(err, ErrNotFound):
			return err
		}

		attachments, err := encodeAttachments(m.Attachments)
		if err != nil {
			return err
		}
		var replyTo *int64
		if m.ReplyToID != 0 {
			replyTo = &m.ReplyToID
		}
		var mentions []int64
		if len(m.Mentions) > 0 {
			mentions = m.Mentions
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO messages (id, channel_id, author_id, client_nonce, body, reply_to_id, attachments, mentions)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			m.ID, m.ChannelID, m.AuthorID, pgUUID(m.ClientNonce), m.Body, replyTo, attachments, mentions,
		); err != nil {
			return fmt.Errorf("insert message: %w", err)
		}

		if in.BumpChannel {
			if _, err := tx.Exec(ctx,
				`UPDATE channels SET last_message_id = GREATEST(last_message_id, $2) WHERE id = $1`,
				m.ChannelID, m.ID); err != nil {
				return fmt.Errorf("bump channel: %w", err)
			}
		}

		if _, err := tx.Exec(ctx, `
INSERT INTO read_states (user_id, channel_id, last_read_id) VALUES ($1, $2, $3)
ON CONFLICT (user_id, channel_id)
DO UPDATE SET last_read_id = GREATEST(read_states.last_read_id, EXCLUDED.last_read_id)`,
			m.AuthorID, m.ChannelID, m.ID); err != nil {
			return fmt.Errorf("update sender read state: %w", err)
		}

		if len(in.MentionCounters) > 0 {
			if _, err := tx.Exec(ctx, `
INSERT INTO read_states (user_id, channel_id, mention_count)
SELECT uid, $2::bigint, 1 FROM unnest($1::bigint[]) AS uid
ON CONFLICT (user_id, channel_id)
DO UPDATE SET mention_count = read_states.mention_count + 1`,
				in.MentionCounters, m.ChannelID); err != nil {
				return fmt.Errorf("bump mention counters: %w", err)
			}
		}

		if err := emitEvents(ctx, tx, m, emit); err != nil {
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("messages: create: %w", err)
	}
	if existing != nil {
		return existing, false, nil
	}
	return m, created, nil
}

// EditMessage implements Store.
func (s *PGStore) EditMessage(ctx context.Context, in EditInput, emit EmitFunc) (*Record, error) {
	var rec *Record
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var mentions []int64
		if len(in.Mentions) > 0 {
			mentions = in.Mentions
		}
		tag, err := tx.Exec(ctx, `
UPDATE messages SET body = $4, mentions = $5, edited_at = now()
WHERE channel_id = $1 AND id = $2 AND author_id = $3 AND deleted_at IS NULL`,
			in.ChannelID, in.MessageID, in.AuthorID, in.Body, mentions)
		if err != nil {
			return fmt.Errorf("update message: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if rec, err = getRecord(ctx, tx, whereByID, in.ChannelID, in.MessageID); err != nil {
			return err
		}
		if err := loadReactions(ctx, tx, in.ChannelID, in.ViewerID, []*Record{rec}); err != nil {
			return err
		}
		return emitEvents(ctx, tx, rec, emit)
	})
	if err != nil {
		return nil, wrapNotFound("edit", err)
	}
	return rec, nil
}

// DeleteMessage implements Store.
func (s *PGStore) DeleteMessage(ctx context.Context, channelID, messageID int64, emit EmitFunc) (*Record, bool, error) {
	var (
		rec     *Record
		deleted bool
	)
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE messages SET deleted_at = now() WHERE channel_id = $1 AND id = $2 AND deleted_at IS NULL`,
			channelID, messageID)
		if err != nil {
			return fmt.Errorf("soft-delete message: %w", err)
		}
		if rec, err = getRecord(ctx, tx, whereByID, channelID, messageID); err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // already deleted
		}
		deleted = true
		return emitEvents(ctx, tx, rec, emit)
	})
	if err != nil {
		return nil, false, wrapNotFound("delete", err)
	}
	return rec, deleted, nil
}

// ToggleReaction implements Store.
func (s *PGStore) ToggleReaction(ctx context.Context, in ReactionInput, maxEmojis int, emit func(ReactionResult) ([]OutboxEvent, error)) (ReactionResult, error) {
	res := ReactionResult{ChannelID: in.ChannelID, MessageID: in.MessageID, UserID: in.UserID, Emoji: in.Emoji}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Row lock serializes toggles on one message so the distinct-emoji
		// cap and the returned count are exact, and blocks a concurrent
		// delete from slipping in between the check and the insert.
		var deletedAt pgtype.Timestamptz
		err := tx.QueryRow(ctx,
			`SELECT deleted_at FROM messages WHERE channel_id = $1 AND id = $2 FOR UPDATE`,
			in.ChannelID, in.MessageID).Scan(&deletedAt)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && deletedAt.Valid) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock message: %w", err)
		}

		tag, err := tx.Exec(ctx,
			`DELETE FROM message_reactions WHERE channel_id = $1 AND message_id = $2 AND user_id = $3 AND emoji = $4`,
			in.ChannelID, in.MessageID, in.UserID, in.Emoji)
		if err != nil {
			return fmt.Errorf("remove reaction: %w", err)
		}
		if tag.RowsAffected() == 0 {
			var (
				distinct int64
				present  bool
			)
			if err := tx.QueryRow(ctx, `
SELECT count(DISTINCT r.emoji), COALESCE(bool_or(r.emoji = $3), FALSE)
FROM message_reactions r LEFT JOIN users u ON u.id = r.user_id
WHERE r.channel_id = $1 AND r.message_id = $2
  AND (r.user_id = $4 OR NOT COALESCE(u.is_shadowbanned, FALSE))`,
				in.ChannelID, in.MessageID, in.Emoji, in.UserID).Scan(&distinct, &present); err != nil {
				return fmt.Errorf("count reactions: %w", err)
			}
			if !present && distinct >= int64(maxEmojis) {
				return ErrTooManyReactions
			}
			if _, err := tx.Exec(ctx, `
INSERT INTO message_reactions (channel_id, message_id, user_id, emoji) VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING`,
				in.ChannelID, in.MessageID, in.UserID, in.Emoji); err != nil {
				return fmt.Errorf("add reaction: %w", err)
			}
			res.Added = true
		}

		// Shadowbanned reactors are invisible to everyone but themselves.
		var count int64
		if err := tx.QueryRow(ctx, `
SELECT count(*) FROM message_reactions r LEFT JOIN users u ON u.id = r.user_id
WHERE r.channel_id = $1 AND r.message_id = $2 AND r.emoji = $3
  AND (r.user_id = $4 OR NOT COALESCE(u.is_shadowbanned, FALSE))`,
			in.ChannelID, in.MessageID, in.Emoji, in.UserID).Scan(&count); err != nil {
			return fmt.Errorf("count emoji: %w", err)
		}
		res.Count = uint32(min(count, math.MaxUint32))

		events, err := emit(res)
		if err != nil {
			return err
		}
		return insertEvents(ctx, tx, events)
	})
	if err != nil {
		if errors.Is(err, ErrTooManyReactions) {
			return ReactionResult{}, err
		}
		return ReactionResult{}, wrapNotFound("toggle reaction", err)
	}
	return res, nil
}

// AckRead implements Store.
func (s *PGStore) AckRead(ctx context.Context, userID, channelID, lastReadID int64) error {
	_, err := s.db.Exec(ctx, `
INSERT INTO read_states (user_id, channel_id, last_read_id, mention_count)
SELECT $1::bigint, c.id, LEAST($3::bigint, c.last_message_id), 0 FROM channels c WHERE c.id = $2
ON CONFLICT (user_id, channel_id)
DO UPDATE SET last_read_id = GREATEST(read_states.last_read_id, EXCLUDED.last_read_id), mention_count = 0`,
		userID, channelID, lastReadID)
	if err != nil {
		return fmt.Errorf("messages: ack read: %w", err)
	}
	return nil
}

// History implements Store.
func (s *PGStore) History(ctx context.Context, channelID, viewerID, before int64, limit int) ([]*Record, error) {
	if before <= 0 {
		before = math.MaxInt64
	}
	rows, err := s.db.Query(ctx, "SELECT"+recordColumns+recordFrom+`
WHERE m.channel_id = $1 AND m.id < $2
  AND (m.author_id = $3 OR NOT COALESCE(u.is_shadowbanned, FALSE))
ORDER BY m.id DESC
LIMIT $4`, channelID, before, viewerID, limit)
	if err != nil {
		return nil, fmt.Errorf("messages: history: %w", err)
	}
	recs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Record, error) { return scanRecord(row) })
	if err != nil {
		return nil, fmt.Errorf("messages: history: %w", err)
	}
	if err := loadReactions(ctx, s.db, channelID, viewerID, recs); err != nil {
		return nil, err
	}
	return recs, nil
}

// loadReactions fills Reactions on recs (all in channelID) for viewerID.
func loadReactions(ctx context.Context, q querier, channelID, viewerID int64, recs []*Record) error {
	if len(recs) == 0 {
		return nil
	}
	ids := make([]int64, len(recs))
	byID := make(map[int64]*Record, len(recs))
	for i, r := range recs {
		ids[i] = r.ID
		byID[r.ID] = r
	}
	rows, err := q.Query(ctx, `
SELECT r.message_id, r.emoji, count(*), COALESCE(bool_or(r.user_id = $3), FALSE)
FROM message_reactions r LEFT JOIN users u ON u.id = r.user_id
WHERE r.channel_id = $1 AND r.message_id = ANY($2)
  AND (r.user_id = $3 OR NOT COALESCE(u.is_shadowbanned, FALSE))
GROUP BY r.message_id, r.emoji
ORDER BY r.message_id, min(r.created_at), r.emoji`, channelID, ids, viewerID)
	if err != nil {
		return fmt.Errorf("messages: load reactions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			msgID int64
			rc    Reaction
			count int64
		)
		if err := rows.Scan(&msgID, &rc.Emoji, &count, &rc.ReactedBy); err != nil {
			return fmt.Errorf("messages: load reactions: %w", err)
		}
		rc.Count = uint32(min(count, math.MaxUint32))
		if r := byID[msgID]; r != nil {
			r.Reactions = append(r.Reactions, rc)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("messages: load reactions: %w", err)
	}
	return nil
}

func emitEvents(ctx context.Context, tx pgx.Tx, rec *Record, emit EmitFunc) error {
	if emit == nil {
		return nil
	}
	events, err := emit(rec)
	if err != nil {
		return fmt.Errorf("build outbox events: %w", err)
	}
	return insertEvents(ctx, tx, events)
}

func insertEvents(ctx context.Context, tx pgx.Tx, events []OutboxEvent) error {
	if len(events) == 0 {
		return nil
	}
	ids := make([]int64, len(events))
	subjects := make([]string, len(events))
	payloads := make([][]byte, len(events))
	for i, e := range events {
		ids[i], subjects[i], payloads[i] = e.ID, e.Subject, e.Payload
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO event_outbox (id, subject, payload)
SELECT * FROM unnest($1::bigint[], $2::text[], $3::bytea[])`, ids, subjects, payloads); err != nil {
		return fmt.Errorf("insert outbox events: %w", err)
	}
	return nil
}

func encodeAttachments(atts []Attachment) ([]byte, error) {
	if len(atts) == 0 {
		return nil, nil // SQL NULL
	}
	b, err := json.Marshal(atts)
	if err != nil {
		return nil, fmt.Errorf("encode attachments: %w", err)
	}
	return b, nil
}

func pgUUID(u uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: u, Valid: true} }

func wrapNotFound(op string, err error) error {
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	return fmt.Errorf("messages: %s: %w", op, err)
}
