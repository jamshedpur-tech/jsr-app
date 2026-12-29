package mappins

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/outbox"
)

// DB is the subset of *pgxpool.Pool the store uses.
type DB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// querier is implemented by both DB and pgx.Tx.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PGStore implements Store on PostgreSQL.
type PGStore struct {
	db DB
}

// NewPGStore returns a Store backed by db (normally a *pgxpool.Pool).
func NewPGStore(db DB) *PGStore {
	if db == nil {
		panic("mappins: NewPGStore requires a DB")
	}
	return &PGStore{db: db}
}

var _ Store = (*PGStore)(nil)

// sweeperLockKey serializes ExpireDue across core-api instances.
const sweeperLockKey = "jsr:map-sweeper"

// pinSelect loads pins with the author, the viewer's vote ($1) and the linked
// channel. The linked channel is joined only when its community is public, so
// a community that later turns private stops leaking its channel ID and name.
const pinSelect = `
SELECT p.id, p.author_id, p.client_nonce, p.category, p.title, p.description, p.lat_e6, p.lng_e6,
       COALESCE(lc.id, 0), COALESCE(lc.community_id, 0), COALESCE(lc.name, ''),
       p.starts_at, p.expires_at, p.confirm_count, p.clear_count, p.version,
       p.created_at, p.updated_at, p.deleted_at, p.removal_reason,
       u.handle, u.display_name, COALESCE(u.avatar_key, ''), u.verified_badge, u.is_shadowbanned,
       COALESCE(v.value, 0)
FROM map_pins p
JOIN users u ON u.id = p.author_id
LEFT JOIN (channels lc JOIN communities lco ON lco.id = lc.community_id AND lco.is_public)
       ON lc.id = p.linked_channel_id
LEFT JOIN map_pin_votes v ON v.pin_id = p.id AND v.user_id = $1
`

func scanPin(row pgx.Row) (*Pin, error) {
	var (
		p                          Pin
		nonce                      pgtype.UUID
		category, removal, badge   int16
		myVote                     int16
		starts, expires, deletedAt pgtype.Timestamptz
	)
	if err := row.Scan(
		&p.ID, &p.AuthorID, &nonce, &category, &p.Title, &p.Description, &p.LatE6, &p.LngE6,
		&p.LinkedChannelID, &p.LinkedCommunityID, &p.LinkedChannelName,
		&starts, &expires, &p.ConfirmCount, &p.ClearCount, &p.Version,
		&p.CreatedAt, &p.UpdatedAt, &deletedAt, &removal,
		&p.Author.Handle, &p.Author.DisplayName, &p.Author.AvatarKey, &badge, &p.Author.Shadowbanned,
		&myVote,
	); err != nil {
		return nil, err
	}
	p.ClientNonce = uuid.UUID(nonce.Bytes)
	p.Category = jsrv1.MapPinCategory(category)
	p.RemovalReason = jsrv1.MapPinRemovalReason(removal)
	p.Author.VerifiedBadge = uint32(uint16(badge))
	p.MyVote = int32(myVote)
	p.StartsAt = tsTime(starts)
	p.ExpiresAt = tsTime(expires)
	p.DeletedAt = tsTime(deletedAt)
	return &p, nil
}

// getPin loads one pin; ErrNotFound when absent.
func getPin(ctx context.Context, q querier, where string, args ...any) (*Pin, error) {
	p, err := scanPin(q.QueryRow(ctx, pinSelect+where, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("mappins: load pin: %w", err)
	}
	return p, nil
}

const (
	whereByID    = `WHERE p.id = $2`
	whereByNonce = `WHERE p.author_id = $1 AND p.client_nonce = $2`
)

const viewerSelect = `
SELECT handle, display_name, COALESCE(avatar_key, ''), verified_badge, is_shadowbanned, platform_role
FROM users WHERE id = $1`

// Viewer implements Store.
func (s *PGStore) Viewer(ctx context.Context, userID int64) (Viewer, error) {
	return loadViewer(ctx, s.db, userID, "")
}

// loadViewer reads a user's profile; lock is an optional locking clause.
func loadViewer(ctx context.Context, q querier, userID int64, lock string) (Viewer, error) {
	v := Viewer{ID: userID}
	var badge int16
	err := q.QueryRow(ctx, viewerSelect+lock, userID).Scan(&v.Handle, &v.DisplayName, &v.AvatarKey, &badge, &v.Shadowbanned, &v.PlatformRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return Viewer{}, ErrNotFound
	}
	if err != nil {
		return Viewer{}, fmt.Errorf("mappins: load viewer: %w", err)
	}
	v.VerifiedBadge = uint32(uint16(badge))
	return v, nil
}

// FindByNonce implements Store.
func (s *PGStore) FindByNonce(ctx context.Context, authorID int64, nonce uuid.UUID) (*Pin, error) {
	return getPin(ctx, s.db, whereByNonce, authorID, pgUUID(nonce))
}

// Get implements Store.
func (s *PGStore) Get(ctx context.Context, pinID, viewerID int64) (*Pin, error) {
	return getPin(ctx, s.db, whereByID, viewerID, pinID)
}

const channelLinkSelect = `
SELECT c.community_id, c.name, co.is_public, ms.role_bits
FROM channels c
JOIN communities co ON co.id = c.community_id
JOIN memberships ms ON ms.community_id = c.community_id AND ms.user_id = $2
WHERE c.id = $1 AND c.kind <> $3`

// ChannelLink implements Store.
func (s *PGStore) ChannelLink(ctx context.Context, channelID, userID int64) (ChannelLink, error) {
	return loadChannelLink(ctx, s.db, channelID, userID, "")
}

// loadChannelLink reads a channel link; lock is an optional locking clause.
func loadChannelLink(ctx context.Context, q querier, channelID, userID int64, lock string) (ChannelLink, error) {
	l := ChannelLink{ChannelID: channelID}
	var bits int64
	err := q.QueryRow(ctx, channelLinkSelect+lock, channelID, userID, int16(rbac.ChannelKindVoice)).Scan(&l.CommunityID, &l.Name, &l.Public, &bits)
	if errors.Is(err, pgx.ErrNoRows) {
		return ChannelLink{}, ErrNotFound
	}
	if err != nil {
		return ChannelLink{}, fmt.Errorf("mappins: channel link: %w", err)
	}
	l.RoleBits = uint64(bits)
	return l, nil
}

// Create implements Store.
func (s *PGStore) Create(ctx context.Context, in CreateInput, emit EmitPin) (*Pin, bool, error) {
	p := in.Pin
	var (
		existing *Pin
		created  bool
	)
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Per-author lock: serializes the nonce check, the active-pin count and
		// the insert, so concurrent creates cannot exceed MaxActive.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"map-pin-author:"+strconv.FormatInt(p.AuthorID, 10)); err != nil {
			return fmt.Errorf("lock author: %w", err)
		}
		switch e, err := getPin(ctx, tx, whereByNonce, p.AuthorID, pgUUID(p.ClientNonce)); {
		case err == nil:
			existing = e
			return nil
		case !errors.Is(err, ErrNotFound):
			return err
		}
		// Re-check authorization under row locks: FOR SHARE blocks a
		// concurrent shadowban, role change, kick or privacy change until we
		// commit (and makes us wait for one already in progress), so the
		// outbox row is built from state that is current at commit time.
		author, err := loadViewer(ctx, tx, p.AuthorID, ` FOR SHARE`)
		if err != nil {
			return err
		}
		p.Author = author.Author()
		if p.Category == jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TOLL_INFRA && !author.Moderator() {
			return ErrNotModerator
		}
		if p.LinkedChannelID != 0 {
			link, err := loadChannelLink(ctx, tx, p.LinkedChannelID, p.AuthorID, ` FOR SHARE OF c, co, ms`)
			if errors.Is(err, ErrNotFound) {
				return ErrChannelNotFound
			}
			if err != nil {
				return err
			}
			if err := checkLink(link); err != nil {
				return err
			}
			p.LinkedCommunityID, p.LinkedChannelName = link.CommunityID, link.Name
		}
		if in.MaxActive > 0 && !author.Moderator() {
			var n int
			if err := tx.QueryRow(ctx, `
SELECT count(*) FROM map_pins
WHERE author_id = $1 AND deleted_at IS NULL AND (expires_at IS NULL OR expires_at > now())`,
				p.AuthorID).Scan(&n); err != nil {
				return fmt.Errorf("count active pins: %w", err)
			}
			if n >= in.MaxActive {
				return ErrTooManyActive
			}
		}
		err = tx.QueryRow(ctx, `
INSERT INTO map_pins (id, author_id, client_nonce, category, title, description,
                      lat_e6, lng_e6, linked_channel_id, starts_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, nullif($9::bigint, 0), $10, $11)
ON CONFLICT (author_id, client_nonce) DO NOTHING
RETURNING created_at, updated_at, version`,
			p.ID, p.AuthorID, pgUUID(p.ClientNonce), int16(p.Category), p.Title, p.Description,
			p.LatE6, p.LngE6, p.LinkedChannelID, tsArg(p.StartsAt), tsArg(p.ExpiresAt),
		).Scan(&p.CreatedAt, &p.UpdatedAt, &p.Version)
		if errors.Is(err, pgx.ErrNoRows) {
			// Unreachable under the author lock; handled for safety.
			existing, err = getPin(ctx, tx, whereByNonce, p.AuthorID, pgUUID(p.ClientNonce))
			return err
		}
		if err != nil {
			return fmt.Errorf("insert pin: %w", err)
		}
		created = true
		return emitRows(ctx, tx, func() ([]outbox.Row, error) { return emit(p) })
	})
	if err != nil {
		return nil, false, wrapErr("create", err)
	}
	if existing != nil {
		return existing, false, nil
	}
	return p, created, nil
}

// List implements Store.
func (s *PGStore) List(ctx context.Context, viewerID, sinceMs int64) (ListResult, error) {
	var res ListResult
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&res.DBNow); err != nil {
			return fmt.Errorf("snapshot time: %w", err)
		}
		res.Full = sinceMs == 0 || sinceMs < res.DBNow.Add(-TombstoneRetention).UnixMilli()
		var since any // NULL selects every live pin
		if !res.Full {
			since = time.UnixMilli(sinceMs)
			// The second branch reports pins past expires_at that the sweeper
			// has not marked yet, so delta sync does not depend on its timing.
			rows, err := tx.Query(ctx, `
SELECT p.id, p.version, p.removal_reason FROM map_pins p JOIN users u ON u.id = p.author_id
WHERE p.deleted_at IS NOT NULL AND p.updated_at > $2 AND (p.author_id = $1 OR NOT u.is_shadowbanned)
UNION ALL
SELECT p.id, p.version, 1::smallint FROM map_pins p JOIN users u ON u.id = p.author_id
WHERE p.deleted_at IS NULL AND p.expires_at <= now() AND p.expires_at > $2
  AND (p.author_id = $1 OR NOT u.is_shadowbanned)
ORDER BY 1
LIMIT $3`, viewerID, since, MaxListPins+1)
			if err != nil {
				return fmt.Errorf("query removals: %w", err)
			}
			res.Removed, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Removal, error) {
				var (
					rm     Removal
					reason int16
				)
				err := row.Scan(&rm.PinID, &rm.Version, &reason)
				rm.Reason = jsrv1.MapPinRemovalReason(reason)
				return rm, err
			})
			if err != nil {
				return fmt.Errorf("scan removals: %w", err)
			}
			if len(res.Removed) > MaxListPins {
				// Too much churn to replay: send a full snapshot instead.
				res.Full, res.Removed, since = true, nil, nil
			}
		}
		rows, err := tx.Query(ctx, pinSelect+`
WHERE p.deleted_at IS NULL
  AND (p.expires_at IS NULL OR p.expires_at > now())
  AND (p.author_id = $1 OR NOT u.is_shadowbanned)
  AND ($2::timestamptz IS NULL OR p.updated_at > $2)
ORDER BY p.updated_at, p.id
LIMIT $3`, viewerID, since, MaxListPins+1)
		if err != nil {
			return fmt.Errorf("query pins: %w", err)
		}
		res.Pins, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Pin, error) { return scanPin(row) })
		if err != nil {
			return fmt.Errorf("scan pins: %w", err)
		}
		// One extra row tells us the page is incomplete; the handler then
		// resumes from the last returned pin instead of the snapshot time.
		if len(res.Pins) > MaxListPins {
			res.Pins, res.Truncated = res.Pins[:MaxListPins], true
		}
		return nil
	})
	if err != nil {
		return ListResult{}, fmt.Errorf("mappins: list: %w", err)
	}
	return res, nil
}

// Vote implements Store.
func (s *PGStore) Vote(ctx context.Context, in VoteInput, emit func(VoteResult) ([]outbox.Row, error)) (VoteResult, error) {
	var res VoteResult
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// The pin row lock serializes every vote on this pin, so the counter
		// math below runs on a stable state.
		var (
			authorID             int64
			category             int16
			st                   voteState
			expiresAt            pgtype.Timestamptz
			deleted, expired, sb bool
		)
		err := tx.QueryRow(ctx, `
SELECT p.author_id, p.category, p.expires_at, p.created_at, p.confirm_count, p.clear_count,
       p.deleted_at IS NOT NULL, (p.expires_at IS NOT NULL AND p.expires_at <= now()), u.is_shadowbanned
FROM map_pins p JOIN users u ON u.id = p.author_id
WHERE p.id = $1
FOR UPDATE OF p`, in.PinID).Scan(&authorID, &category, &expiresAt, &st.CreatedAt, &st.ConfirmCount, &st.ClearCount,
			&deleted, &expired, &sb)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (deleted || expired)) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock pin: %w", err)
		}
		if authorID == in.Voter.ID {
			return ErrOwnPin
		}
		if sb {
			return ErrNotFound // hidden from everyone but its author
		}
		st.Category = jsrv1.MapPinCategory(category)
		st.ExpiresAt = tsTime(expiresAt)

		var (
			prev        int16
			prevCounted bool
		)
		err = tx.QueryRow(ctx, `SELECT value, counted FROM map_pin_votes WHERE pin_id = $1 AND user_id = $2`,
			in.PinID, in.Voter.ID).Scan(&prev, &prevCounted)
		hadVote := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("load vote: %w", err)
		}
		var voterSB bool
		if err := tx.QueryRow(ctx, `SELECT is_shadowbanned FROM users WHERE id = $1 FOR SHARE`, in.Voter.ID).Scan(&voterSB); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("load voter: %w", err)
		}
		counted := !voterSB
		if hadVote && int32(prev) == in.Value && (prevCounted || !counted) {
			res.Pin, err = getPin(ctx, tx, whereByID, in.Voter.ID, in.PinID)
			if err == nil && !prevCounted {
				addOwnVote(res.Pin, in.Value)
			}
			return err
		}
		res.Changed = true

		if !counted && hadVote && prevCounted {
			// Shadowbanned voter changing a vote cast before the ban: the old
			// value is still in the public counters, so the stored row must
			// keep both its value and counted = TRUE. Rewriting it would let
			// a later unban double-count. Nothing is written; only the
			// response shows the new vote.
			if res.Pin, err = getPin(ctx, tx, whereByID, in.Voter.ID, in.PinID); err != nil {
				return err
			}
			showOwnVote(res.Pin, int32(prev), in.Value)
			return nil
		}

		if _, err := tx.Exec(ctx, `
INSERT INTO map_pin_votes (pin_id, user_id, value, counted) VALUES ($1, $2, $3, $4)
ON CONFLICT (pin_id, user_id) DO UPDATE
  SET value = EXCLUDED.value, counted = EXCLUDED.counted, updated_at = now()`,
			in.PinID, in.Voter.ID, int16(in.Value), counted); err != nil {
			return fmt.Errorf("upsert vote: %w", err)
		}

		if !counted {
			// Shadowbanned voter with no counted vote: public counters, TTL
			// and outbox untouched; the voter sees their own vote added locally.
			if res.Pin, err = getPin(ctx, tx, whereByID, in.Voter.ID, in.PinID); err != nil {
				return err
			}
			addOwnVote(res.Pin, in.Value)
			return nil
		}

		dConfirm, dClear := voteDeltas(int32(prev), prevCounted, in.Value, true)
		out := applyVote(st, dConfirm, dClear, extendsTTL(hadVote, in.Value, true))
		reason := jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_UNSPECIFIED
		if out.Cleared {
			reason = jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_CROWD_CLEARED
		}
		if _, err := tx.Exec(ctx, `
UPDATE map_pins SET
  confirm_count = $2, clear_count = $3, expires_at = $4,
  deleted_at = CASE WHEN $5::smallint <> 0 THEN now() END, removal_reason = $5,
  version = version + 1, updated_at = clock_timestamp()
WHERE id = $1`, in.PinID, out.ConfirmCount, out.ClearCount, tsArg(out.ExpiresAt), int16(reason)); err != nil {
			return fmt.Errorf("update pin: %w", err)
		}
		if res.Pin, err = getPin(ctx, tx, whereByID, in.Voter.ID, in.PinID); err != nil {
			return err
		}
		res.Removed = out.Cleared
		return emitRows(ctx, tx, func() ([]outbox.Row, error) { return emit(res) })
	})
	if err != nil {
		return VoteResult{}, wrapErr("vote", err)
	}
	return res, nil
}

// addOwnVote shows an uncounted (shadowbanned) vote to its voter only.
func addOwnVote(p *Pin, value int32) {
	if value == 1 {
		p.ConfirmCount++
	} else {
		p.ClearCount++
	}
}

// showOwnVote shows a shadowbanned voter their new vote in place of their
// counted vote prev, without changing what is stored.
func showOwnVote(p *Pin, prev, value int32) {
	dConfirm, dClear := voteDeltas(prev, true, value, true)
	p.ConfirmCount = max(0, p.ConfirmCount+dConfirm)
	p.ClearCount = max(0, p.ClearCount+dClear)
	p.MyVote = value
}

// Remove implements Store.
func (s *PGStore) Remove(ctx context.Context, pinID int64, reason jsrv1.MapPinRemovalReason, emit EmitRemovals) (bool, error) {
	var removed bool
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		rm := Removal{PinID: pinID, Reason: reason}
		err := tx.QueryRow(ctx, `
UPDATE map_pins p SET deleted_at = now(), removal_reason = $2, version = p.version + 1,
       updated_at = clock_timestamp()
FROM users u
WHERE p.id = $1 AND u.id = p.author_id AND p.deleted_at IS NULL
  AND (p.expires_at IS NULL OR p.expires_at > now())
RETURNING p.version, u.is_shadowbanned`, pinID, int16(reason)).Scan(&rm.Version, &rm.AuthorShadowbanned)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // already removed, or expired and left to the sweeper
		}
		if err != nil {
			return fmt.Errorf("remove pin: %w", err)
		}
		removed = true
		return emitRows(ctx, tx, func() ([]outbox.Row, error) { return emit([]Removal{rm}) })
	})
	if err != nil {
		return false, wrapErr("remove", err)
	}
	return removed, nil
}

// ExpireDue implements SweepStore.
func (s *PGStore) ExpireDue(ctx context.Context, limit int, emit EmitRemovals) (int, error) {
	var n int
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`,
			sweeperLockKey).Scan(&locked); err != nil {
			return fmt.Errorf("sweeper lock: %w", err)
		}
		if !locked {
			return nil // another instance is sweeping
		}
		rows, err := tx.Query(ctx, `
WITH due AS (
  SELECT id FROM map_pins
  WHERE deleted_at IS NULL AND expires_at <= now()
  ORDER BY expires_at
  LIMIT $1
  FOR UPDATE SKIP LOCKED
)
UPDATE map_pins p
SET deleted_at = now(), removal_reason = $2, version = p.version + 1, updated_at = clock_timestamp()
FROM due, users u
WHERE p.id = due.id AND u.id = p.author_id
RETURNING p.id, p.version, u.is_shadowbanned`, limit, int16(jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED))
		if err != nil {
			return fmt.Errorf("expire pins: %w", err)
		}
		rms, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Removal, error) {
			rm := Removal{Reason: jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED}
			err := row.Scan(&rm.PinID, &rm.Version, &rm.AuthorShadowbanned)
			return rm, err
		})
		if err != nil {
			return fmt.Errorf("expire pins: %w", err)
		}
		n = len(rms)
		if n == 0 {
			return nil
		}
		return emitRows(ctx, tx, func() ([]outbox.Row, error) { return emit(rms) })
	})
	if err != nil {
		return 0, fmt.Errorf("mappins: expire: %w", err)
	}
	return n, nil
}

// PurgeTombstones implements SweepStore. Pins with an open report (status 0)
// are kept as evidence; their votes go with them via ON DELETE CASCADE.
func (s *PGStore) PurgeTombstones(ctx context.Context, limit int) (int, error) {
	tag, err := s.db.Exec(ctx, `
DELETE FROM map_pins WHERE id IN (
  SELECT p.id FROM map_pins p
  WHERE p.deleted_at < now() - make_interval(secs => $1)
    AND NOT EXISTS (SELECT 1 FROM reports r WHERE r.map_pin_id = p.id AND r.status = 0)
  LIMIT $2)`, TombstoneRetention.Seconds(), limit)
	if err != nil {
		return 0, fmt.Errorf("mappins: purge tombstones: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// emitRows builds outbox rows and inserts them in tx.
func emitRows(ctx context.Context, tx pgx.Tx, build func() ([]outbox.Row, error)) error {
	rows, err := build()
	if err != nil {
		return fmt.Errorf("build outbox rows: %w", err)
	}
	return insertOutbox(ctx, tx, rows)
}

// insertOutbox writes rows to event_outbox, like messages.insertEvents.
func insertOutbox(ctx context.Context, tx pgx.Tx, rows []outbox.Row) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]int64, len(rows))
	subjects := make([]string, len(rows))
	payloads := make([][]byte, len(rows))
	for i, r := range rows {
		ids[i], subjects[i], payloads[i] = r.ID, r.Subject, r.Payload
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO event_outbox (id, subject, payload)
SELECT * FROM unnest($1::bigint[], $2::text[], $3::bytea[])`, ids, subjects, payloads); err != nil {
		return fmt.Errorf("insert outbox rows: %w", err)
	}
	return nil
}

func pgUUID(u uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: u, Valid: true} }

// tsArg maps the zero time to SQL NULL.
func tsArg(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func tsTime(t pgtype.Timestamptz) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time
}

func wrapErr(op string, err error) error {
	for _, sentinel := range []error{ErrNotFound, ErrOwnPin, ErrTooManyActive,
		ErrNotModerator, ErrChannelNotFound, ErrChannelNoRead, ErrChannelNotPublic} {
		if errors.Is(err, sentinel) {
			return sentinel
		}
	}
	return fmt.Errorf("mappins: %s: %w", op, err)
}
