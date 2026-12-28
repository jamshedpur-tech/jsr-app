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
		ch, err := s.CreateChannel(ctx, NewChannel{ID: 600, CommunityID: 10, Name: "events", Kind: int16(rbac.ChannelKindAnnouncement), SlowmodeSec: 30})
		if err != nil {
			t.Fatal(err)
		}
		if ch.GetPosition() != 8 || ch.GetKind() != jsrv1.ChannelKind_CHANNEL_KIND_ANNOUNCEMENT || ch.GetSlowmodeSec() != 30 {
			t.Fatalf("appended channel %v", ch)
		}
		ch, err = s.CreateChannel(ctx, NewChannel{ID: 601, CommunityID: 10, Name: "voice", Kind: int16(rbac.ChannelKindVoice), Position: 3})
		if err != nil || ch.GetPosition() != 3 {
			t.Fatalf("explicit position %v %v", ch, err)
		}
		var kind int16
		_ = pool.QueryRow(ctx, `SELECT kind FROM channels WHERE id = 601`).Scan(&kind)
		if kind != 2 {
			t.Fatalf("stored kind %d", kind)
		}
		if _, err := s.CreateChannel(ctx, NewChannel{ID: 602, CommunityID: 999, Name: "x"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown community: %v", err)
		}
	})

	t.Run("members", func(t *testing.T) {
		list, err := s.Members(ctx, 500, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 || list[0].GetUserId() != 7 || list[0].GetRoleBits() != rbac.RoleOwner ||
			list[1].GetUserId() != 8 || list[1].GetHandle() != "maker" || list[1].GetRoleBits() != rbac.RoleMember {
			t.Fatalf("members %v", list)
		}
		if list, _ := s.Members(ctx, 500, 1); len(list) != 1 {
			t.Fatalf("limit ignored: %d", len(list))
		}
	})
}
