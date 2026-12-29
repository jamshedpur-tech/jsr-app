// Package suppress removes push recipients who should not get a push right
// now: users currently connected to gateway-ws (Valkey presence key
// p:<user_id>) and users who muted the community (memberships.muted_until).
package suppress

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/valkey-io/valkey-go"
)

// PresenceKeyPrefix is the Valkey key prefix gateway-ws refreshes with
// SETEX for every connected user.
const PresenceKeyPrefix = "p:"

// DefaultMGetBatch is the number of keys per MGET command. Batches are sent
// in one pipelined round trip.
const DefaultMGetBatch = 256

// PresenceKey returns the Valkey presence key for userID.
func PresenceKey(userID int64) string {
	return PresenceKeyPrefix + strconv.FormatInt(userID, 10)
}

// Presence reports which users are online.
type Presence interface {
	Online(ctx context.Context, userIDs []int64) (map[int64]bool, error)
}

// Mutes reports which users have muted a community.
type Mutes interface {
	Muted(ctx context.Context, communityID int64, userIDs []int64) (map[int64]bool, error)
}

// ValkeyPresence implements Presence with pipelined MGET p:<id>... commands.
type ValkeyPresence struct {
	Client    valkey.Client
	BatchSize int // keys per MGET; 0 means DefaultMGetBatch
}

// Online implements Presence. A user is online if their presence key exists.
func (v *ValkeyPresence) Online(ctx context.Context, userIDs []int64) (map[int64]bool, error) {
	online := make(map[int64]bool)
	if len(userIDs) == 0 {
		return online, nil
	}
	batch := v.BatchSize
	if batch <= 0 {
		batch = DefaultMGetBatch
	}
	cmds := make(valkey.Commands, 0, (len(userIDs)+batch-1)/batch)
	for start := 0; start < len(userIDs); start += batch {
		end := min(start+batch, len(userIDs))
		keys := make([]string, 0, end-start)
		for _, id := range userIDs[start:end] {
			keys = append(keys, PresenceKey(id))
		}
		cmds = append(cmds, v.Client.B().Mget().Key(keys...).Build())
	}
	for i, res := range v.Client.DoMulti(ctx, cmds...) {
		vals, err := res.ToArray()
		if err != nil {
			return nil, fmt.Errorf("suppress: presence MGET: %w", err)
		}
		ids := userIDs[i*batch : min((i+1)*batch, len(userIDs))]
		if len(vals) != len(ids) {
			return nil, fmt.Errorf("suppress: presence MGET returned %d values for %d keys", len(vals), len(ids))
		}
		for j := range vals {
			if !vals[j].IsNil() {
				online[ids[j]] = true
			}
		}
	}
	return online, nil
}

// Querier is the subset of pgxpool.Pool used by PGMutes.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

const mutedSQL = `SELECT user_id FROM memberships
WHERE community_id = $1 AND user_id = ANY($2) AND muted_until > now()`

// PGMutes implements Mutes against the memberships table.
type PGMutes struct {
	DB Querier
}

// Muted implements Mutes.
func (m *PGMutes) Muted(ctx context.Context, communityID int64, userIDs []int64) (map[int64]bool, error) {
	muted := make(map[int64]bool)
	if communityID == 0 || len(userIDs) == 0 {
		return muted, nil
	}
	rows, err := m.DB.Query(ctx, mutedSQL, communityID, userIDs)
	if err != nil {
		return nil, fmt.Errorf("suppress: query mutes: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("suppress: scan mutes: %w", err)
	}
	for _, id := range ids {
		muted[id] = true
	}
	return muted, nil
}

// Result is the outcome of Filter.
type Result struct {
	Deliver []int64 // recipients that should get a push, input order kept
	Online  int     // suppressed because connected to gateway-ws
	Muted   int     // suppressed because the community is muted
}

// Suppressor combines presence and mute checks.
type Suppressor struct {
	Presence Presence
	Mutes    Mutes
	Log      *slog.Logger
}

// Filter returns the recipients of a push in communityID (0 for DMs) that
// are neither online nor muted.
//
// Presence errors fail open: Valkey is a volatile LRU cache, so an outage
// must not silence every push; the cost is a redundant push to online
// users. Mute errors are returned so the caller can retry, because pushing
// to a user who muted the community is worse than a delayed push.
func (s *Suppressor) Filter(ctx context.Context, communityID int64, userIDs []int64) (Result, error) {
	res := Result{}
	if len(userIDs) == 0 {
		return res, nil
	}
	online, err := s.Presence.Online(ctx, userIDs)
	if err != nil {
		s.logger().WarnContext(ctx, "presence lookup failed; not suppressing online users", "err", err)
		online = nil
	}
	offline := make([]int64, 0, len(userIDs))
	for _, id := range userIDs {
		if online[id] {
			res.Online++
			continue
		}
		offline = append(offline, id)
	}
	if communityID == 0 || len(offline) == 0 {
		res.Deliver = offline
		return res, nil
	}
	muted, err := s.Mutes.Muted(ctx, communityID, offline)
	if err != nil {
		return Result{}, err
	}
	res.Deliver = offline[:0]
	for _, id := range offline {
		if muted[id] {
			res.Muted++
			continue
		}
		res.Deliver = append(res.Deliver, id)
	}
	return res, nil
}

func (s *Suppressor) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}
