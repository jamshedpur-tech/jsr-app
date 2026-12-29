package communities

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jamshedpur-tech/jsr-app/backend/migrations"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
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
	name := "jsr_test_communities_" + strings.ToLower(rand.Text()[:10])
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

func TestPGStoreLive(t *testing.T) {
	pool := livePool(t)
	ctx := context.Background()
	s := NewPGStore(pool)
	mustExec(t, pool, `INSERT INTO users (id, handle, display_name, email) VALUES
		(7, 'dev', 'Dev', 'dev@example.com'), (8, 'maker', 'Maker', 'maker@example.com')`)

	t.Run("create community", func(t *testing.T) {
		c, err := s.CreateCommunity(ctx, NewCommunity{
			ID: 500, OwnerID: 7, Slug: "bistupur-devs", Name: "Bistupur Devs", Category: "Tech",
			IsPublic: false, InviteCode: "PRIV2345", OwnerRoleBits: rbac.RoleOwner,
			DefaultChannel: NewChannel{ID: 501, Name: "general", Kind: int16(rbac.ChannelKindText)},
		})
		if err != nil {
			t.Fatal(err)
		}
		if c.GetMemberCount() != 1 || c.GetCreatedAtMs() == 0 || c.GetIconKey() != "" {
			t.Fatalf("community %v", c)
		}
		var kind, pos int16
		var name string
		if err := pool.QueryRow(ctx, `SELECT name, kind, position FROM channels WHERE id = 501 AND community_id = 500`).
			Scan(&name, &kind, &pos); err != nil || name != "general" || kind != 0 || pos != 0 {
			t.Fatalf("default channel %q kind=%d pos=%d err=%v", name, kind, pos, err)
		}
		bits, err := s.MemberRoleBits(ctx, 500, 7)
		if err != nil || bits != rbac.RoleOwner {
			t.Fatalf("owner bits %b err %v", bits, err)
		}

		_, err = s.CreateCommunity(ctx, NewCommunity{ID: 510, OwnerID: 7, Slug: "bistupur-devs", Name: "x",
			InviteCode: "OTHER234", DefaultChannel: NewChannel{ID: 511, Name: "general"}})
		if !errors.Is(err, ErrSlugTaken) {
			t.Fatalf("duplicate slug: %v", err)
		}
		_, err = s.CreateCommunity(ctx, NewCommunity{ID: 520, OwnerID: 7, Slug: "other", Name: "x",
			InviteCode: "PRIV2345", DefaultChannel: NewChannel{ID: 521, Name: "general"}})
		if !errors.Is(err, ErrInviteCodeTaken) {
			t.Fatalf("duplicate invite code: %v", err)
		}
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM channels WHERE id IN (511, 521)`).Scan(&n)
		if n != 0 {
			t.Fatal("failed create left a channel behind")
		}
	})

	t.Run("discover", func(t *testing.T) {
		all, err := s.Discover(ctx, DiscoverFilter{Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if len(all) != 3 { // seeds only; the private community is hidden
			t.Fatalf("discover %d communities", len(all))
		}
		for _, c := range all {
			if c.GetInviteCode() != "" || c.GetMemberCount() != 1 || !c.GetIsPublic() {
				t.Fatalf("discover entry %v", c)
			}
		}
		got, _ := s.Discover(ctx, DiscoverFilter{Query: "NIT", Limit: 50})
		if len(got) != 1 || got[0].GetSlug() != "nit-jsr" {
			t.Fatalf("q=NIT: %v", got)
		}
		got, _ = s.Discover(ctx, DiscoverFilter{Category: "City", Limit: 50})
		if len(got) != 1 || got[0].GetSlug() != "steel-city" {
			t.Fatalf("category=City: %v", got)
		}
		got, _ = s.Discover(ctx, DiscoverFilter{Query: "%", Limit: 50})
		if len(got) != 0 {
			t.Fatalf("literal %% matched %d", len(got))
		}
	})

	t.Run("join", func(t *testing.T) {
		c, err := s.Join(ctx, JoinTarget{Code: "jsrtech"}, 8, rbac.RoleMember)
		if err != nil || c.GetId() != 10 || c.GetMemberCount() != 2 || c.GetInviteCode() != "JSRTECH" {
			t.Fatalf("join by code: %v %v", c, err)
		}
		c, err = s.Join(ctx, JoinTarget{Code: "JSRTECH"}, 8, rbac.RoleMember)
		if err != nil || c.GetMemberCount() != 2 {
			t.Fatalf("rejoin must be idempotent: %v %v", c, err)
		}
		if c, err = s.Join(ctx, JoinTarget{Code: "steel-city"}, 8, rbac.RoleMember); err != nil || c.GetId() != 30 {
			t.Fatalf("join by slug: %v %v", c, err)
		}
		if c, err = s.Join(ctx, JoinTarget{CommunityID: 20}, 8, rbac.RoleMember); err != nil || c.GetId() != 20 {
			t.Fatalf("join by id: %v %v", c, err)
		}
		bits, _ := s.MemberRoleBits(ctx, 10, 8)
		if bits != rbac.RoleMember {
			t.Fatalf("member bits %b", bits)
		}
		for _, target := range []JoinTarget{{CommunityID: 500}, {Code: "bistupur-devs"}, {Code: "NOPE"}, {CommunityID: 999}} {
			if _, err := s.Join(ctx, target, 8, rbac.RoleMember); !errors.Is(err, ErrNotFound) {
				t.Fatalf("join %+v: %v, want ErrNotFound", target, err)
			}
		}
		if c, err = s.Join(ctx, JoinTarget{Code: "priv2345"}, 8, rbac.RoleMember); err != nil || c.GetId() != 500 {
			t.Fatalf("private by invite: %v %v", c, err)
		}
		// The owner rejoining keeps owner bits.
		if _, err := s.Join(ctx, JoinTarget{Code: "PRIV2345"}, 7, rbac.RoleMember); err != nil {
			t.Fatal(err)
		}
		if bits, _ := s.MemberRoleBits(ctx, 500, 7); bits != rbac.RoleOwner {
			t.Fatalf("owner downgraded to %b", bits)
		}
		if _, err := s.MemberRoleBits(ctx, 500, 1); !errors.Is(err, ErrNotMember) {
			t.Fatalf("non-member: %v", err)
		}
	})

	t.Run("create channel", func(t *testing.T) {
		// User 8 joined community 10 as a plain member; user 7 never did.
		if _, err := s.CreateChannel(ctx, 8, NewChannel{ID: 600, CommunityID: 10, Name: "events"}); !errors.Is(err, ErrForbidden) {
			t.Fatalf("member: %v, want ErrForbidden", err)
		}
		if _, err := s.CreateChannel(ctx, 7, NewChannel{ID: 600, CommunityID: 10, Name: "events"}); !errors.Is(err, ErrNotMember) {
			t.Fatalf("non-member: %v, want ErrNotMember", err)
		}
		if _, err := s.CreateChannel(ctx, 8, NewChannel{ID: 602, CommunityID: 999, Name: "x"}); !errors.Is(err, ErrNotMember) {
			t.Fatalf("unknown community: %v, want ErrNotMember", err)
		}
		assertNoChannel(t, pool, 600, 602)

		mustExec(t, pool, `UPDATE memberships SET role_bits = $1 WHERE community_id = 10 AND user_id = 8`,
			int64(rbac.RoleMember|rbac.PermManageChans))
		ch, err := s.CreateChannel(ctx, 8, NewChannel{ID: 600, CommunityID: 10, Name: "events", Kind: int16(rbac.ChannelKindAnnouncement), SlowmodeSec: 30})
		if err != nil {
			t.Fatal(err)
		}
		if ch.GetPosition() != 8 || ch.GetKind() != jsrv1.ChannelKind_CHANNEL_KIND_ANNOUNCEMENT || ch.GetSlowmodeSec() != 30 {
			t.Fatalf("appended channel %v", ch)
		}
		ch, err = s.CreateChannel(ctx, 8, NewChannel{ID: 601, CommunityID: 10, Name: "voice", Kind: int16(rbac.ChannelKindVoice), Position: 3})
		if err != nil || ch.GetPosition() != 3 {
			t.Fatalf("explicit position %v %v", ch, err)
		}
		var kind int16
		_ = pool.QueryRow(ctx, `SELECT kind FROM channels WHERE id = 601`).Scan(&kind)
		if kind != 2 {
			t.Fatalf("stored kind %d", kind)
		}
	})

	// Regression for the authorization/write race: a demotion that is in
	// flight when CreateChannel starts must be honored, not overtaken.
	t.Run("create channel waits for concurrent revocation", func(t *testing.T) {
		demote, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = demote.Rollback(ctx) }()
		if _, err := demote.Exec(ctx, `UPDATE memberships SET role_bits = $1 WHERE community_id = 10 AND user_id = 8`,
			int64(rbac.RoleMember)); err != nil {
			t.Fatal(err)
		}

		done := make(chan error, 1)
		go func() {
			_, err := s.CreateChannel(ctx, 8, NewChannel{ID: 610, CommunityID: 10, Name: "late"})
			done <- err
		}()
		var result error
		select {
		case result = <-done:
			t.Fatalf("CreateChannel finished (%v) while the demotion was uncommitted; it must wait on the membership row", result)
		case <-waitForLockWaiter(t, pool):
		}
		if err := demote.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case result = <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("CreateChannel still blocked after the demotion committed")
		}
		if !errors.Is(result, ErrForbidden) {
			t.Fatalf("after concurrent demotion: %v, want ErrForbidden", result)
		}
		assertNoChannel(t, pool, 610)
	})

	t.Run("members", func(t *testing.T) {
		list, err := s.Members(ctx, 8, 500, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 || list[0].GetUserId() != 7 || list[0].GetRoleBits() != rbac.RoleOwner ||
			list[1].GetUserId() != 8 || list[1].GetHandle() != "maker" || list[1].GetRoleBits() != rbac.RoleMember {
			t.Fatalf("members %v", list)
		}
		if list, _ := s.Members(ctx, 7, 500, 1); len(list) != 1 {
			t.Fatalf("limit ignored: %d", len(list))
		}
		if _, err := s.Members(ctx, 7, 10, 100); !errors.Is(err, ErrNotMember) {
			t.Fatalf("non-member: %v, want ErrNotMember", err)
		}
		mustExec(t, pool, `UPDATE memberships SET role_bits = 0 WHERE community_id = 20 AND user_id = 8`)
		if _, err := s.Members(ctx, 8, 20, 100); !errors.Is(err, ErrForbidden) {
			t.Fatalf("member without read: %v, want ErrForbidden", err)
		}
	})

	// Regression for the authorization/read race: removing the caller and
	// adding a member between the check and the listing must not change
	// what this call returns; the next call is refused.
	t.Run("members snapshot survives revocation", func(t *testing.T) {
		hooked := NewPGStore(&hookDB{Pool: pool, beforeSecond: func() {
			mustExec(t, pool, `DELETE FROM memberships WHERE community_id = 500 AND user_id = 8`)
			mustExec(t, pool, `INSERT INTO users (id, handle, display_name, email) VALUES (9, 'late', 'Late', 'late@example.com')`)
			mustExec(t, pool, `INSERT INTO memberships (community_id, user_id, role_bits) VALUES (500, 9, $1)`, int64(rbac.RoleMember))
		}})
		list, err := hooked.Members(ctx, 8, 500, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 || list[0].GetUserId() != 7 || list[1].GetUserId() != 8 {
			t.Fatalf("members %v, want the snapshot the check authorized", list)
		}
		if _, err := s.Members(ctx, 8, 500, 100); !errors.Is(err, ErrNotMember) {
			t.Fatalf("after removal: %v, want ErrNotMember", err)
		}
	})
}

func assertNoChannel(t *testing.T, pool *pgxpool.Pool, ids ...int64) {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM channels WHERE id = ANY($1)`, ids).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d of channels %v exist, want none", n, ids)
	}
}

// waitForLockWaiter returns a channel closed once a session in this test
// database is waiting on a heavyweight lock.
func waitForLockWaiter(t *testing.T, pool *pgxpool.Pool) <-chan struct{} {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	ch := make(chan struct{})
	go func() {
		defer cancel()
		for ctx.Err() == nil {
			var n int
			err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n)
			if err == nil && n > 0 {
				close(ch)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return ch
}

// hookDB runs beforeSecond just before the second statement of each
// transaction, from another connection, to inject a concurrent write.
type hookDB struct {
	*pgxpool.Pool
	beforeSecond func()
}

func (h *hookDB) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	tx, err := h.Pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &hookTx{Tx: tx, hook: h.beforeSecond}, nil
}

type hookTx struct {
	pgx.Tx
	stmts int
	hook  func()
}

func (t *hookTx) before() {
	t.stmts++
	if t.stmts == 2 && t.hook != nil {
		t.hook()
	}
}

func (t *hookTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	t.before()
	return t.Tx.Query(ctx, sql, args...)
}

func (t *hookTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	t.before()
	return t.Tx.QueryRow(ctx, sql, args...)
}
