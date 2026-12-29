package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/communities"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
)

// UnreadCountCap bounds the per-channel unread count computed at bootstrap
// so a long-idle member does not force a full channel scan. Clients show
// counts at the cap as "999+".
const UnreadCountCap = 1000

// DB is the subset of *pgxpool.Pool used by PGStore. Every read runs in a
// transaction so it sees one snapshot.
type DB interface {
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}

// PGStore implements Store on PostgreSQL.
type PGStore struct {
	db DB
}

// NewPGStore returns a Store backed by db (normally a *pgxpool.Pool).
func NewPGStore(db DB) *PGStore {
	return &PGStore{db: db}
}

var _ Store = (*PGStore)(nil)

var permRead = int64(rbac.PermRead)

// Bootstrap implements Store. All reads share one repeatable-read snapshot so
// channels never reference a community missing from the same response.
func (s *PGStore) Bootstrap(ctx context.Context, userID int64) (*jsrv1.BootstrapResponse, error) {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("bootstrap begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		u       jsrv1.UserProfile
		badge   int16
		created time.Time
	)
	err = tx.QueryRow(ctx, `SELECT id, handle, display_name, COALESCE(avatar_key, ''), email, verified_badge, created_at
FROM users WHERE id = $1`, userID).Scan(&u.Id, &u.Handle, &u.DisplayName, &u.AvatarKey, &u.Email, &badge, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("bootstrap user: %w", err)
	}
	u.VerifiedBadge = uint32(uint16(badge))
	u.CreatedAtMs = created.UnixMilli()

	resp := &jsrv1.BootstrapResponse{User: &u}
	if resp.Communities, err = joinedCommunities(ctx, tx, userID); err != nil {
		return nil, err
	}
	if resp.Channels, err = readableChannelStates(ctx, tx, userID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("bootstrap commit: %w", err)
	}
	return resp, nil
}

func joinedCommunities(ctx context.Context, tx pgx.Tx, userID int64) ([]*jsrv1.Community, error) {
	rows, err := tx.Query(ctx, `SELECT c.id, c.slug, c.name, c.description, COALESCE(c.icon_key, ''), c.owner_id,
	c.invite_code, c.is_public, c.category, c.created_at,
	(SELECT count(*) FROM memberships mc WHERE mc.community_id = c.id)
FROM memberships m
JOIN communities c ON c.id = m.community_id
WHERE m.user_id = $1
ORDER BY m.joined_at, c.id`, userID)
	if err != nil {
		return nil, fmt.Errorf("bootstrap communities: %w", err)
	}
	defer rows.Close()
	var out []*jsrv1.Community
	for rows.Next() {
		var (
			c       jsrv1.Community
			created time.Time
			count   int64
		)
		if err := rows.Scan(&c.Id, &c.Slug, &c.Name, &c.Description, &c.IconKey, &c.OwnerId,
			&c.InviteCode, &c.IsPublic, &c.Category, &created, &count); err != nil {
			return nil, fmt.Errorf("bootstrap communities scan: %w", err)
		}
		c.CreatedAtMs = created.UnixMilli()
		c.MemberCount = clampUint32(count)
		out = append(out, &c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("bootstrap communities rows: %w", err)
	}
	return out, nil
}

// readableChannelStates lists channels the user can read with their read
// state. unread_count counts other members' live messages after
// last_read_id, capped at UnreadCountCap.
func readableChannelStates(ctx context.Context, tx pgx.Tx, userID int64) ([]*jsrv1.Channel, error) {
	rows, err := tx.Query(ctx, `SELECT ch.id, ch.community_id, ch.name, ch.topic, ch.kind, ch.slowmode_sec, ch.position,
	ch.last_message_id, COALESCE(rs.last_read_id, 0), COALESCE(rs.mention_count, 0),
	(SELECT count(*) FROM (
		SELECT 1 FROM messages msg
		WHERE msg.channel_id = ch.id AND msg.id > COALESCE(rs.last_read_id, 0)
		  AND msg.deleted_at IS NULL AND msg.author_id <> $1
		LIMIT $3) unread)
FROM memberships m
JOIN channels ch ON ch.community_id = m.community_id
LEFT JOIN read_states rs ON rs.user_id = $1 AND rs.channel_id = ch.id
WHERE m.user_id = $1 AND (m.role_bits & $2) = $2
ORDER BY m.joined_at, ch.community_id, ch.position, ch.id`, userID, permRead, UnreadCountCap)
	if err != nil {
		return nil, fmt.Errorf("bootstrap channels: %w", err)
	}
	defer rows.Close()
	var out []*jsrv1.Channel
	for rows.Next() {
		var (
			ch                  jsrv1.Channel
			kind, slowmode, pos int16
			mentions            int32
			unread              int64
		)
		if err := rows.Scan(&ch.Id, &ch.CommunityId, &ch.Name, &ch.Topic, &kind, &slowmode, &pos,
			&ch.LastMessageId, &ch.LastReadId, &mentions, &unread); err != nil {
			return nil, fmt.Errorf("bootstrap channels scan: %w", err)
		}
		ch.Kind = communities.KindToProto(kind)
		ch.SlowmodeSec = uint32(max(slowmode, 0))
		ch.Position = uint32(max(pos, 0))
		ch.MentionCount = uint32(max(mentions, 0))
		ch.UnreadCount = clampUint32(unread)
		out = append(out, &ch)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("bootstrap channels rows: %w", err)
	}
	return out, nil
}

// Sync implements Store. The permission check, the message page and the
// reactions share one repeatable-read snapshot, so a membership revoked
// after the check cannot expose messages written after the revocation.
func (s *PGStore) Sync(ctx context.Context, userID int64, cursors []Cursor, limits PageLimits) ([]*jsrv1.SyncChannelMessages, error) {
	p, pages := newPager(cursors, limits)
	if len(cursors) == 0 || limits.Messages <= 0 {
		return pages, nil
	}
	chans := make([]int64, len(cursors))
	after := make([]int64, len(cursors))
	for i, c := range cursors {
		chans[i], after[i] = c.ChannelID, c.LastSeenID
	}

	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("sync begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var readable int
	if err := tx.QueryRow(ctx, `SELECT count(*)
FROM channels ch
JOIN memberships m ON m.community_id = ch.community_id AND m.user_id = $1
WHERE ch.id = ANY($2::bigint[]) AND (m.role_bits & $3) = $3`, userID, chans, permRead).Scan(&readable); err != nil {
		return nil, fmt.Errorf("sync readable channels: %w", err)
	}
	if readable != len(chans) { // cursor channel IDs are unique
		return nil, ErrForbidden
	}

	live, err := pageMessages(ctx, tx, userID, p, chans, after, limits.Messages+1)
	if err != nil {
		return nil, err
	}
	if err := addReactions(ctx, tx, userID, live); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("sync commit: %w", err)
	}
	return pages, nil
}

type messageKey struct{ channel, message int64 }

// pageMessages fetches up to limit messages per cursor (one more than the
// page size, so the pager can detect has_more) and feeds them to p in
// cursor order. Rows the pager drops are not retained. It returns the kept
// live messages for reaction hydration.
func pageMessages(ctx context.Context, tx pgx.Tx, userID int64, p *pager, chans, after []int64, limit int) (map[messageKey]*jsrv1.Message, error) {
	rows, err := tx.Query(ctx, `SELECT page.*
FROM unnest($1::bigint[], $2::bigint[]) WITH ORDINALITY AS cur(channel_id, last_seen_id, ord)
CROSS JOIN LATERAL (
	SELECT m.id, m.channel_id, m.author_id,
		COALESCE(u.handle, ''), COALESCE(u.display_name, ''), COALESCE(u.avatar_key, ''), COALESCE(u.verified_badge, 0),
		m.client_nonce::text, m.body, COALESCE(m.reply_to_id, 0), m.attachments, m.mentions, m.edited_at,
		m.deleted_at IS NOT NULL
	FROM messages m
	LEFT JOIN users u ON u.id = m.author_id
	WHERE m.channel_id = cur.channel_id AND m.id > cur.last_seen_id
	  AND (m.author_id = $4 OR NOT COALESCE(u.is_shadowbanned, FALSE))
	ORDER BY m.id
	LIMIT $3
) page
ORDER BY cur.ord, page.id`, chans, after, limit, userID)
	if err != nil {
		return nil, fmt.Errorf("messages after: %w", err)
	}
	defer rows.Close()

	live := make(map[messageKey]*jsrv1.Message)
	for rows.Next() {
		var (
			m           jsrv1.Message
			badge       int16
			attachments []byte
			mentions    []int64
			edited      *time.Time
		)
		if err := rows.Scan(&m.Id, &m.ChannelId, &m.AuthorId, &m.AuthorHandle, &m.AuthorDisplayName,
			&m.AuthorAvatarKey, &badge, &m.ClientNonce, &m.Body, &m.ReplyToId, &attachments, &mentions,
			&edited, &m.Deleted); err != nil {
			return nil, fmt.Errorf("messages scan: %w", err)
		}
		m.AuthorVerifiedBadge = uint32(uint16(badge))
		m.CreatedAtMs = snowflake.ExtractTime(m.Id).UnixMilli()
		if edited != nil {
			m.EditedAtMs = edited.UnixMilli()
		}
		if m.Deleted {
			m.Body = "" // tombstone: tell the client to drop it, reveal nothing
		} else {
			m.Mentions = mentions
			m.Attachments = decodeAttachments(attachments)
		}
		if p.add(&m) && !m.Deleted {
			live[messageKey{m.ChannelId, m.Id}] = &m
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("messages rows: %w", err)
	}
	return live, nil
}

// addReactions aggregates reactions onto the live messages.
func addReactions(ctx context.Context, tx pgx.Tx, userID int64, live map[messageKey]*jsrv1.Message) error {
	if len(live) == 0 {
		return nil
	}
	chans := make([]int64, 0, len(live))
	msgs := make([]int64, 0, len(live))
	for k := range live {
		chans = append(chans, k.channel)
		msgs = append(msgs, k.message)
	}
	rows, err := tx.Query(ctx, `SELECT r.channel_id, r.message_id, r.emoji, count(*), bool_or(r.user_id = $3)
FROM message_reactions r
JOIN unnest($1::bigint[], $2::bigint[]) AS k(channel_id, message_id)
  ON r.channel_id = k.channel_id AND r.message_id = k.message_id
LEFT JOIN users u ON u.id = r.user_id
WHERE r.user_id = $3 OR NOT COALESCE(u.is_shadowbanned, FALSE)
GROUP BY r.channel_id, r.message_id, r.emoji
ORDER BY r.channel_id, r.message_id, min(r.created_at), r.emoji`, chans, msgs, userID)
	if err != nil {
		return fmt.Errorf("reactions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			k     messageKey
			rc    jsrv1.ReactionCount
			count int64
		)
		if err := rows.Scan(&k.channel, &k.message, &rc.Emoji, &count, &rc.ReactedByMe); err != nil {
			return fmt.Errorf("reactions scan: %w", err)
		}
		rc.Count = clampUint32(count)
		if m := live[k]; m != nil {
			m.Reactions = append(m.Reactions, &rc)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reactions rows: %w", err)
	}
	return nil
}

var attachmentJSON = protojson.UnmarshalOptions{DiscardUnknown: true}

// decodeAttachments parses messages.attachments, a JSON array of Attachment
// objects (proto or JSON field names). Malformed entries are skipped so one
// bad row cannot break a whole sync page.
func decodeAttachments(raw []byte) []*jsrv1.Attachment {
	if len(raw) == 0 {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	out := make([]*jsrv1.Attachment, 0, len(items))
	for _, item := range items {
		var a jsrv1.Attachment
		if err := attachmentJSON.Unmarshal(item, &a); err == nil {
			out = append(out, &a)
		}
	}
	return out
}

func clampUint32(n int64) uint32 {
	switch {
	case n < 0:
		return 0
	case n > math.MaxUint32:
		return math.MaxUint32
	default:
		return uint32(n)
	}
}
