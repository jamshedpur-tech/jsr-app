package mappins

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"google.golang.org/protobuf/proto"

	"github.com/jamshedpur-tech/jsr-app/backend/migrations"
	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/outbox"
)

// livePool creates a throwaway database on the server at
// JSR_TEST_DATABASE_URL (e.g. postgres://postgres@127.0.0.1:5432/postgres),
// applies the embedded migrations and drops it when the test ends.
func livePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("JSR_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("JSR_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	name := "jsr_test_mappins_" + strings.ToLower(rand.Text()[:10])
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = admin.Close(ctx)
	})
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	if err := migrations.Up(ctx, db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pool
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// liveDeltas returns the unpublished map outbox rows and marks them
// published, so each call sees only new rows.
func liveDeltas(t *testing.T, pool *pgxpool.Pool) []*jsrv1.MapPinDelta {
	t.Helper()
	ctx := context.Background()
	rows, err := pool.Query(ctx, `SELECT subject, payload FROM event_outbox WHERE published_at IS NULL ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var out []*jsrv1.MapPinDelta
	for rows.Next() {
		var (
			subject string
			payload []byte
		)
		if err := rows.Scan(&subject, &payload); err != nil {
			t.Fatal(err)
		}
		var f jsrv1.ServerFrame
		if subject != natsub.MapDelta || proto.Unmarshal(payload, &f) != nil || f.GetMapDelta() == nil {
			t.Fatalf("unexpected outbox row on %q", subject)
		}
		out = append(out, f.GetMapDelta())
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	mustExec(t, pool, `UPDATE event_outbox SET published_at = now() WHERE published_at IS NULL`)
	return out
}

func TestPGStoreLive(t *testing.T) {
	pool := livePool(t)
	ctx := context.Background()

	const (
		lAlice, lBob, lCarol, lDave, lMod, lShadow = int64(1001), int64(1002), int64(1003), int64(1004), int64(1010), int64(1020)
		lPublic, lPrivate                          = int64(900), int64(901)
		lChPublic, lChPrivate, lChVoice            = int64(9001), int64(9002), int64(9003)
	)
	mustExec(t, pool, `INSERT INTO users (id, handle, display_name, email, is_shadowbanned, platform_role) VALUES
 (1001,'alice','Alice','a@x.invalid',FALSE,0), (1002,'bob','Bob','b@x.invalid',FALSE,0),
 (1003,'carol','Carol','c@x.invalid',FALSE,0), (1004,'dave','Dave','d@x.invalid',FALSE,0),
 (1010,'mapmod','Mod','m@x.invalid',FALSE,1), (1020,'shadow','Shadow','s@x.invalid',TRUE,0)`)
	mustExec(t, pool, `INSERT INTO communities (id, slug, name, owner_id, invite_code, is_public) VALUES
 (900,'pub','Public',1001,'PUB900',TRUE), (901,'priv','Private',1001,'PRIV901',FALSE)`)
	mustExec(t, pool, `INSERT INTO channels (id, community_id, name, kind) VALUES
 (9001,900,'traffic-updates',0), (9002,901,'secret',0), (9003,900,'voice',2)`)
	mustExec(t, pool, `INSERT INTO memberships (community_id, user_id, role_bits) VALUES ($1,$2,$3), ($4,$2,$3)`,
		lPublic, lAlice, int64(rbac.RoleMember), lPrivate)

	store := NewPGStore(pool)
	lim, _ := httpx.NewMemoryRateLimiter(httpx.Limit{Burst: 1000, Interval: time.Millisecond}, nil)
	idGen := &counterIDs{}
	idGen.n.Store(1_000_000)
	h, err := New(Config{Store: store, IDs: idGen, CreateRate: lim, VoteRate: lim, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, mux: testMux(h)}
	start := time.Now().Add(-time.Second)

	// Create, replay, outbox.
	traffic := e.create(lAlice, pinReq(catTraffic, "Jam"), http.StatusCreated)
	if d := liveDeltas(t, pool); len(d) != 1 || d[0].Upserted[0].Id != traffic.Id || d[0].Upserted[0].AuthorHandle != "alice" {
		t.Fatalf("create delta: %v", d)
	}
	replayReq := pinReq(catTraffic, "Replay")
	first := e.create(lBob, replayReq, http.StatusCreated)
	if again := e.create(lBob, replayReq, http.StatusOK); again.Id != first.Id {
		t.Fatal("replay")
	}
	liveDeltas(t, pool)

	// Linked channels.
	event := func() *jsrv1.CreateMapPinRequest {
		r := pinReq(catEvent, "Meetup")
		r.EndsAtMs = time.Now().Add(3 * time.Hour).UnixMilli()
		r.LinkedChannelId = lChPublic
		return r
	}
	ev := e.create(lAlice, event(), http.StatusCreated)
	if ev.LinkedChannelId != lChPublic || ev.LinkedCommunityId != lPublic || ev.LinkedChannelName != "traffic-updates" {
		t.Fatalf("linked: %v", ev)
	}
	for _, tc := range []struct {
		uid, ch int64
		want    int
	}{{lAlice, lChPrivate, 400}, {lAlice, lChVoice, 404}, {lBob, lChPublic, 404}, {lBob, lChPrivate, 404}, {lAlice, 77, 404}} {
		r := event()
		r.LinkedChannelId = tc.ch
		e.create(tc.uid, r, tc.want)
	}

	// Active pin cap, checked in the insert transaction.
	util := e.create(lAlice, pinReq(catUtility, "Water cut"), http.StatusCreated)
	if w := e.do("POST", "/v1/map/pins", lAlice, pinReq(catTraffic, "4th")); w.Code != 429 || errCode(t, w) != CodeActivePinLimit {
		t.Fatalf("4th: %d %s", w.Code, w.Body)
	}
	liveDeltas(t, pool)

	// Concurrent creates cannot overshoot the cap.
	codes := make(chan int, 6)
	for range 6 {
		go func() { codes <- e.do("POST", "/v1/map/pins", lDave, pinReq(catTraffic, "race")).Code }()
	}
	created := 0
	for range 6 {
		if <-codes == http.StatusCreated {
			created++
		}
	}
	if created != MaxActivePins {
		t.Fatalf("concurrent creates: %d succeeded, want %d", created, MaxActivePins)
	}
	mustExec(t, pool, `DELETE FROM map_pins WHERE author_id = $1`, lDave)
	liveDeltas(t, pool)

	// Shadowbanned author.
	hidden := e.create(lShadow, pinReq(catTraffic, "Hidden"), http.StatusCreated)
	if d := liveDeltas(t, pool); len(d) != 0 {
		t.Fatalf("shadow create broadcast: %v", d)
	}
	full := e.list(lBob, 0)
	got := map[int64]*jsrv1.MapPin{}
	for _, p := range full.Pins {
		got[p.Id] = p
	}
	if !full.FullSnapshot || got[hidden.Id] != nil || got[traffic.Id] == nil || got[2001] == nil || !got[2001].Permanent ||
		got[ev.Id].LinkedChannelName != "traffic-updates" || len(full.Pins) != 8+4 {
		t.Fatalf("full list for bob: %d pins %v", len(full.Pins), ids(full.Pins))
	}
	if !containsID(e.list(lShadow, 0).Pins, hidden.Id) {
		t.Fatal("shadowbanned author cannot see own pin")
	}
	// A community turning private stops exposing the link.
	mustExec(t, pool, `UPDATE communities SET is_public = FALSE WHERE id = $1`, lPublic)
	for _, p := range e.list(lBob, 0).Pins {
		if p.Id == ev.Id && (p.LinkedChannelId != 0 || p.LinkedCommunityId != 0 || p.LinkedChannelName != "") {
			t.Fatalf("private link leaked: %v", p)
		}
	}
	mustExec(t, pool, `UPDATE communities SET is_public = TRUE WHERE id = $1`, lPublic)

	// Votes.
	e.vote(lAlice, traffic.Id, 1, http.StatusForbidden)
	res := e.vote(lBob, traffic.Id, 1, http.StatusOK)
	if res.Pin.ConfirmCount != 1 || res.Pin.MyVote != 1 || res.Pin.ExpiresAtMs != traffic.ExpiresAtMs+VoteExtension.Milliseconds() {
		t.Fatalf("+1: %v (created expires %d)", res, traffic.ExpiresAtMs)
	}
	e.vote(lBob, traffic.Id, 1, http.StatusOK) // no-op
	if d := liveDeltas(t, pool); len(d) != 1 || d[0].Upserted[0].MyVote != 0 {
		t.Fatalf("vote deltas: %v", d)
	}
	res = e.vote(lBob, traffic.Id, -1, http.StatusOK)
	if res.Pin.ConfirmCount != 0 || res.Pin.ClearCount != 1 {
		t.Fatalf("flip: %v", res)
	}
	e.vote(lCarol, traffic.Id, -1, http.StatusOK)
	if res = e.vote(lDave, traffic.Id, -1, http.StatusOK); !res.Removed {
		t.Fatalf("crowd clear: %v", res)
	}
	d := liveDeltas(t, pool)
	if last := d[len(d)-1]; len(last.Removed) != 1 || last.Removed[0].Reason != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_CROWD_CLEARED {
		t.Fatalf("crowd clear delta: %v", d)
	}

	res = e.vote(lShadow, util.Id, 1, http.StatusOK)
	var confirm int32
	if err := pool.QueryRow(ctx, `SELECT confirm_count FROM map_pins WHERE id = $1`, util.Id).Scan(&confirm); err != nil {
		t.Fatal(err)
	}
	if res.Pin.ConfirmCount != 1 || confirm != 0 || len(liveDeltas(t, pool)) != 0 {
		t.Fatalf("shadow vote: response %d, stored %d", res.Pin.ConfirmCount, confirm)
	}
	e.vote(lBob, hidden.Id, 1, http.StatusNotFound)

	for _, v := range []int64{lAlice, lBob, lCarol, lDave} {
		if r := e.vote(v, 2001, -1, http.StatusOK); r.Removed {
			t.Fatal("permanent pin crowd-cleared")
		}
	}
	if d := liveDeltas(t, pool); len(d) != 4 || d[3].Upserted[0].ClearCount != 4 || !d[3].Upserted[0].Permanent {
		t.Fatalf("permanent pin vote deltas: %v", d)
	}

	// Removal.
	if c := e.remove(lBob, util.Id); c != 403 {
		t.Fatalf("bob removes alice's pin: %d", c)
	}
	if c := e.remove(lAlice, 2001); c != 403 {
		t.Fatalf("alice removes infra: %d", c)
	}
	if e.remove(lMod, util.Id) != 204 || e.remove(lAlice, ev.Id) != 204 || e.remove(lShadow, hidden.Id) != 204 {
		t.Fatal("removals")
	}
	if d := liveDeltas(t, pool); len(d) != 2 ||
		d[0].Removed[0].Reason != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_MODERATOR ||
		d[1].Removed[0].Reason != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_AUTHOR {
		t.Fatalf("removal deltas: %v", d)
	}
	delta := e.list(lBob, start.UnixMilli())
	reasons := map[int64]jsrv1.MapPinRemovalReason{}
	for _, rm := range delta.Removed {
		reasons[rm.PinId] = rm.Reason
	}
	if delta.FullSnapshot || len(reasons) != 3 || reasons[traffic.Id] != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_CROWD_CLEARED ||
		reasons[util.Id] != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_MODERATOR ||
		reasons[ev.Id] != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_AUTHOR {
		t.Fatalf("delta removals: %v", delta.Removed)
	}
	if !containsID(delta.Pins, 2001) || containsID(delta.Pins, 2002) {
		t.Fatalf("delta pins: %v", ids(delta.Pins))
	}

	// Sweeper: due pins of bob and shadow; only bob's is broadcast.
	due := e.create(lCarol, pinReq(catTraffic, "Due"), http.StatusCreated)
	hidden2 := e.create(lShadow, pinReq(catTraffic, "Hidden due"), http.StatusCreated)
	liveDeltas(t, pool)
	mustExec(t, pool, `UPDATE map_pins SET expires_at = now() - interval '2 minutes' WHERE id = $1`, hidden2.Id)
	mustExec(t, pool, `UPDATE map_pins SET expires_at = now() - interval '1 minute' WHERE id = $1`, due.Id)
	beforeSweep := time.Now().Add(-5 * time.Minute).UnixMilli()
	if rm := e.list(lBob, beforeSweep).Removed; !containsRemoval(rm, due.Id) {
		t.Fatalf("unswept expiry missing from delta: %v", rm)
	}

	// Another instance holding the sweeper lock makes ExpireDue a no-op.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, sweeperLockKey); err != nil {
		t.Fatal(err)
	}
	if n, err := store.ExpireDue(ctx, 10, func([]Removal) ([]outbox.Row, error) { return nil, nil }); err != nil || n != 0 {
		t.Fatalf("locked ExpireDue: %d %v", n, err)
	}
	_ = tx.Rollback(ctx)

	s := NewSweeper(store, idGen, nil, slog.New(slog.DiscardHandler))
	s.batch = 1
	if n := s.sweep(ctx); n != 2 {
		t.Fatalf("swept %d", n)
	}
	d = liveDeltas(t, pool)
	if len(d) != 1 || len(d[0].Removed) != 1 || d[0].Removed[0].PinId != due.Id ||
		d[0].Removed[0].Reason != jsrv1.MapPinRemovalReason_MAP_PIN_REMOVAL_REASON_EXPIRED {
		t.Fatalf("sweep deltas: %v", d)
	}

	// Purge: old tombstones go unless an open report holds them.
	mustExec(t, pool, `UPDATE map_pins SET deleted_at = now() - interval '8 days' WHERE id = ANY($1)`, []int64{traffic.Id, ev.Id})
	mustExec(t, pool, `INSERT INTO reports (id, reporter_id, map_pin_id, reason) VALUES (1, $1, $2, 1)`, lBob, ev.Id)
	if n, err := store.PurgeTombstones(ctx, 100); err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
	var left []int64
	rows, _ := pool.Query(ctx, `SELECT id FROM map_pins WHERE id = ANY($1) ORDER BY id`, []int64{traffic.Id, ev.Id})
	if left, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil || len(left) != 1 || left[0] != ev.Id {
		t.Fatalf("after purge: %v %v", left, err)
	}
}

// liveEnv seeds users alice (1001), bob (1002), carol (1003) and the map
// moderator (1010), a public and a private community with one text channel
// each (9001, 9002) where alice is a member, and returns a handler env.
func liveEnv(t *testing.T) (*pgxpool.Pool, *PGStore, *env, *counterIDs) {
	t.Helper()
	pool := livePool(t)
	mustExec(t, pool, `INSERT INTO users (id, handle, display_name, email, is_shadowbanned, platform_role) VALUES
 (1001,'alice','Alice','a@x.invalid',FALSE,0), (1002,'bob','Bob','b@x.invalid',FALSE,0),
 (1003,'carol','Carol','c@x.invalid',FALSE,0), (1010,'mapmod','Mod','m@x.invalid',FALSE,1)`)
	mustExec(t, pool, `INSERT INTO communities (id, slug, name, owner_id, invite_code, is_public) VALUES
 (900,'pub','Public',1001,'PUB900',TRUE), (901,'priv','Private',1001,'PRIV901',FALSE)`)
	mustExec(t, pool, `INSERT INTO channels (id, community_id, name, kind) VALUES
 (9001,900,'traffic-updates',0), (9002,901,'secret',0)`)
	mustExec(t, pool, `INSERT INTO memberships (community_id, user_id, role_bits) VALUES (900,1001,$1), (901,1001,$1)`,
		int64(rbac.RoleMember))
	store := NewPGStore(pool)
	lim, _ := httpx.NewMemoryRateLimiter(httpx.Limit{Burst: 1000, Interval: time.Millisecond}, nil)
	idGen := &counterIDs{}
	idGen.n.Store(1_000_000)
	h, err := New(Config{Store: store, IDs: idGen, CreateRate: lim, VoteRate: lim, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return pool, store, &env{t: t, mux: testMux(h)}, idGen
}

func scanRow[T any](t *testing.T, pool *pgxpool.Pool, sql string, args ...any) T {
	t.Helper()
	rows, err := pool.Query(context.Background(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	v, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[T])
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return v
}

// Regression (PR #51 review): a counted vote flipped while shadowbanned keeps
// its stored value and counted flag, so lifting the ban never double-counts.
func TestPGStoreShadowbannedFlipKeepsCountedVoteLive(t *testing.T) {
	pool, _, e, _ := liveEnv(t)
	type counts struct{ Confirm, Clear int32 }
	type vote struct {
		Value   int16
		Counted bool
	}
	pin := e.create(1001, pinReq(catUtility, "Water cut"), http.StatusCreated)
	pinCounts := func() counts {
		return scanRow[counts](t, pool, `SELECT confirm_count, clear_count FROM map_pins WHERE id = $1`, pin.Id)
	}
	bobVote := func() vote {
		return scanRow[vote](t, pool, `SELECT value, counted FROM map_pin_votes WHERE pin_id = $1 AND user_id = 1002`, pin.Id)
	}
	e.vote(1002, pin.Id, 1, http.StatusOK)
	liveDeltas(t, pool)

	mustExec(t, pool, `UPDATE users SET is_shadowbanned = TRUE WHERE id = 1002`)
	for range 2 {
		res := e.vote(1002, pin.Id, -1, http.StatusOK)
		if res.MyVote != -1 || res.Pin.MyVote != -1 || res.Pin.ConfirmCount != 0 || res.Pin.ClearCount != 1 {
			t.Fatalf("banned flip as seen by voter: %v", res)
		}
		if c, v := pinCounts(), bobVote(); c != (counts{1, 0}) || v != (vote{1, true}) {
			t.Fatalf("banned flip changed stored state: pin %+v vote %+v", c, v)
		}
	}
	if d := liveDeltas(t, pool); len(d) != 0 {
		t.Fatalf("banned flip broadcast: %v", d)
	}

	mustExec(t, pool, `UPDATE users SET is_shadowbanned = FALSE WHERE id = 1002`)
	e.vote(1002, pin.Id, -1, http.StatusOK)
	if c, v := pinCounts(), bobVote(); c != (counts{0, 1}) || v != (vote{-1, true}) {
		t.Fatalf("unbanned flip: pin %+v vote %+v", c, v)
	}
	e.vote(1002, pin.Id, 1, http.StatusOK)
	if c := pinCounts(); c != (counts{1, 0}) {
		t.Fatalf("unbanned flip back: %+v", c)
	}

	// A vote first cast while banned is still stored uncounted and counted
	// once after the ban is lifted.
	mustExec(t, pool, `UPDATE users SET is_shadowbanned = TRUE WHERE id = 1003`)
	e.vote(1003, pin.Id, -1, http.StatusOK)
	mustExec(t, pool, `UPDATE users SET is_shadowbanned = FALSE WHERE id = 1003`)
	e.vote(1003, pin.Id, -1, http.StatusOK)
	if c := pinCounts(); c != (counts{1, 1}) {
		t.Fatalf("vote cast while banned, then counted: %+v", c)
	}
}

// Regression (PR #51 review): Create re-reads the author and the linked
// channel inside its transaction, so stale handler checks cannot publish a
// private channel or a shadowbanned pin.
func TestPGStoreCreateRechecksAuthorizationLive(t *testing.T) {
	pool, store, _, idGen := liveEnv(t)
	ctx := context.Background()
	newPin := func(author int64, cat jsrv1.MapPinCategory, channel int64) CreateInput {
		id, _ := idGen.Next()
		p := &Pin{ID: id, AuthorID: author, ClientNonce: uuid.New(), Category: cat, Title: "Pin",
			LatE6: 22_800_000, LngE6: 86_200_000, LinkedChannelID: channel,
			// Stale handler view: claims a public link and an unbanned author.
			LinkedCommunityID: 900, LinkedChannelName: "stale", Author: Author{Handle: "stale"}}
		if cat != catInfra {
			p.ExpiresAt = time.Now().Add(time.Hour)
		}
		return CreateInput{Pin: p, MaxActive: MaxActivePins}
	}
	emit := func(p *Pin) ([]outbox.Row, error) {
		if p.Author.Shadowbanned {
			return nil, nil
		}
		return deltaRows(idGen, &jsrv1.MapPinDelta{Upserted: []*jsrv1.MapPin{toProto(p, false)}})
	}
	pinCount := func() int {
		return scanRow[struct{ N int }](t, pool, `SELECT count(*) FROM map_pins WHERE author_id <> 1`).N
	}

	for _, tc := range []struct {
		name string
		in   CreateInput
		want error
	}{
		{"private community", newPin(1001, catEvent, 9002), ErrChannelNotPublic},
		{"not a member", newPin(1002, catEvent, 9001), ErrChannelNotFound},
		{"infra by non-moderator", newPin(1001, catInfra, 0), ErrNotModerator},
		{"unknown author", newPin(4242, catTraffic, 0), ErrNotFound},
	} {
		if _, _, err := store.Create(ctx, tc.in, emit); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	mustExec(t, pool, `UPDATE memberships SET role_bits = $1 WHERE user_id = 1001 AND community_id = 900`, int64(rbac.PermSend))
	if _, _, err := store.Create(ctx, newPin(1001, catEvent, 9001), emit); !errors.Is(err, ErrChannelNoRead) {
		t.Errorf("no read permission: %v", err)
	}
	mustExec(t, pool, `UPDATE memberships SET role_bits = $1 WHERE user_id = 1001 AND community_id = 900`, int64(rbac.RoleMember))
	if n, d := pinCount(), liveDeltas(t, pool); n != 0 || len(d) != 0 {
		t.Fatalf("rejected creates left %d pins, %d outbox rows", n, len(d))
	}

	// Allowed link: the store fills the link fields itself.
	p, created, err := store.Create(ctx, newPin(1001, catEvent, 9001), emit)
	if err != nil || !created || p.LinkedChannelName != "traffic-updates" || p.Author.Handle != "alice" {
		t.Fatalf("allowed create: %+v %v %v", p, created, err)
	}
	liveDeltas(t, pool)

	// Shadowbanned since the handler loaded the viewer: stored, not broadcast.
	mustExec(t, pool, `UPDATE users SET is_shadowbanned = TRUE WHERE id = 1002`)
	if p, _, err := store.Create(ctx, newPin(1002, catTraffic, 0), emit); err != nil || !p.Author.Shadowbanned {
		t.Fatalf("shadowbanned create: %+v %v", p, err)
	}
	if d := liveDeltas(t, pool); len(d) != 0 {
		t.Fatalf("shadowbanned pin broadcast: %v", d)
	}

	// A privacy change in flight when Create starts: Create waits for its
	// commit on the FOR SHARE lock and then sees the community as private.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE communities SET is_public = FALSE WHERE id = 900`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := store.Create(ctx, newPin(1001, catEvent, 9001), emit)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Create did not wait for the community row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrChannelNotPublic) {
		t.Fatalf("create racing a privacy change: %v", err)
	}
	if d := liveDeltas(t, pool); len(d) != 0 {
		t.Fatalf("private channel broadcast: %v", d)
	}
}

// Regression (PR #51 review): more than MaxListPins matching pins must not
// advance next_since_ms past the omitted ones, in full and delta mode.
func TestPGStoreListTruncationLive(t *testing.T) {
	pool, _, e, _ := liveEnv(t)
	const n = MaxListPins + 7
	// 500 µs apart, so pairs share a millisecond, including at the page edge.
	mustExec(t, pool, `
INSERT INTO map_pins (id, author_id, client_nonce, category, title, lat_e6, lng_e6, expires_at, created_at, updated_at)
SELECT 100000 + g, 1002, gen_random_uuid(), 2, 'Jam', 22800000, 86200000, now() + interval '1 hour',
       now() - interval '1 hour', now() - interval '1 hour' + g * interval '500 microseconds'
FROM generate_series(0, $1 - 1) g`, n)
	rows, err := pool.Query(context.Background(), `SELECT id FROM map_pins WHERE deleted_at IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		since int64
		want  int // pins expected across both pages
	}{
		{"full", 0, len(all)}, // includes the seeded infra pins
		{"delta", time.Now().Add(-2 * time.Hour).UnixMilli(), n},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := e.list(1003, tc.since)
			if len(first.Pins) != MaxListPins || first.FullSnapshot != (tc.since == 0) {
				t.Fatalf("first page: %d pins, full %v", len(first.Pins), first.FullSnapshot)
			}
			last := first.Pins[len(first.Pins)-1]
			if first.NextSinceMs >= last.UpdatedAtMs {
				t.Fatalf("cursor %d not before last pin %d", first.NextSinceMs, last.UpdatedAtMs)
			}
			second := e.list(1003, first.NextSinceMs)
			if second.FullSnapshot || len(second.Pins) >= MaxListPins {
				t.Fatalf("second page: %d pins, full %v", len(second.Pins), second.FullSnapshot)
			}
			seen := map[int64]bool{}
			for _, p := range append(first.Pins, second.Pins...) {
				seen[p.Id] = true
			}
			if len(seen) != tc.want {
				t.Fatalf("saw %d distinct pins across pages, want %d", len(seen), tc.want)
			}
		})
	}
}

func containsID(pins []*jsrv1.MapPin, id int64) bool {
	for _, p := range pins {
		if p.Id == id {
			return true
		}
	}
	return false
}

func containsRemoval(rms []*jsrv1.MapPinRemoval, id int64) bool {
	for _, rm := range rms {
		if rm.PinId == id {
			return true
		}
	}
	return false
}
