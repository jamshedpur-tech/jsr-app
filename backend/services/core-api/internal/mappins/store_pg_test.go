package mappins

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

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
