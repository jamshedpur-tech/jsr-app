package sync

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jamshedpur-tech/jsr-app/backend/migrations"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"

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
	name := "jsr_test_sync_" + strings.ToLower(rand.Text()[:10])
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

	// User 7 is a member of community 10; user 8 is a member with read
	// revoked; user 9 belongs to no community.
	mustExec(t, pool, `INSERT INTO users (id, handle, display_name, email, verified_badge) VALUES
		(7, 'dev', 'Dev', 'dev@example.com', 4), (8, 'muted', 'Muted', 'm@example.com', 0),
		(9, 'loner', 'Loner', 'l@example.com', 0)`)
	mustExec(t, pool, `INSERT INTO memberships (community_id, user_id, role_bits) VALUES (10, 7, $1), (10, 8, 0)`,
		int64(rbac.RoleMember))

	// 105 messages in #general (102): 1..100 by the system user, 101..105 by
	// user 7. Message 50 is deleted, message 3 is rich.
	gen, err := snowflake.New(1)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 105)
	for i := range ids {
		if ids[i], err = gen.Next(); err != nil {
			t.Fatal(err)
		}
		author := int64(1)
		if i >= 100 {
			author = 7
		}
		mustExec(t, pool, `INSERT INTO messages (id, channel_id, author_id, client_nonce, body) VALUES ($1, 102, $2, $3, $4)`,
			ids[i], author, fmt.Sprintf("00000000-0000-4000-8000-%012d", i+10), fmt.Sprintf("hello %d", i+1))
	}
	rich, deleted := ids[2], ids[49]
	mustExec(t, pool, `UPDATE messages SET reply_to_id = $2, mentions = ARRAY[7, 1]::bigint[], edited_at = now(),
		attachments = '[{"object_key":"u/1/a.webp","content_type":"image/webp","width":64,"height":48}]'
		WHERE channel_id = 102 AND id = $1`, rich, ids[0])
	mustExec(t, pool, `UPDATE messages SET deleted_at = now() WHERE channel_id = 102 AND id = $1`, deleted)
	mustExec(t, pool, `INSERT INTO message_reactions (channel_id, message_id, user_id, emoji) VALUES
		(102, $1, 7, '🔥'), (102, $1, 1, '🔥'), (102, $1, 1, '👍'), (102, $2, 7, '🔥')`, rich, deleted)
	// User 7 has read through message 90 and was mentioned twice.
	mustExec(t, pool, `INSERT INTO read_states (user_id, channel_id, last_read_id, mention_count) VALUES (7, 102, $1, 2)`, ids[89])

	t.Run("bootstrap", func(t *testing.T) {
		b, err := s.Bootstrap(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		if u := b.GetUser(); u.GetId() != 7 || u.GetHandle() != "dev" || u.GetVerifiedBadge() != 4 || u.GetCreatedAtMs() == 0 {
			t.Fatalf("user %v", u)
		}
		if len(b.GetCommunities()) != 1 || b.GetCommunities()[0].GetId() != 10 ||
			b.GetCommunities()[0].GetMemberCount() != 3 || b.GetCommunities()[0].GetInviteCode() != "JSRTECH" {
			t.Fatalf("communities %v", b.GetCommunities())
		}
		if len(b.GetChannels()) != 8 {
			t.Fatalf("channels %d, want 8", len(b.GetChannels()))
		}
		byID := map[int64]*jsrv1.Channel{}
		for i, ch := range b.GetChannels() {
			byID[ch.GetId()] = ch
			if ch.GetPosition() != uint32(i) {
				t.Fatalf("channels not ordered by position: %v", b.GetChannels())
			}
		}
		g := byID[102]
		// Messages 91..100 are unread; 101..105 are the caller's own.
		if g.GetLastReadId() != ids[89] || g.GetMentionCount() != 2 || g.GetUnreadCount() != 10 {
			t.Fatalf("#general read state %v", g)
		}
		if w := byID[101]; w.GetUnreadCount() != 1 || w.GetLastReadId() != 0 || w.GetLastMessageId() != 1001 {
			t.Fatalf("#welcome %v", w)
		}
		if byID[103].GetKind() != jsrv1.ChannelKind_CHANNEL_KIND_ANNOUNCEMENT || byID[102].GetKind() != jsrv1.ChannelKind_CHANNEL_KIND_TEXT {
			t.Fatal("channel kinds not mapped to proto")
		}

		muted, err := s.Bootstrap(ctx, 8)
		if err != nil || len(muted.GetCommunities()) != 1 || len(muted.GetChannels()) != 0 {
			t.Fatalf("no-read member: %v %v", muted, err)
		}
		if _, err := s.Bootstrap(ctx, 4242); !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("unknown user: %v", err)
		}
	})

	limits := PageLimits{Messages: PageSize, Bytes: MaxPageBytes}

	t.Run("sync permissions", func(t *testing.T) {
		if _, err := s.Sync(ctx, 7, []Cursor{{101, 0}, {102, 0}}, limits); err != nil {
			t.Fatalf("member: %v", err)
		}
		for _, tc := range []struct {
			user    int64
			cursors []Cursor
		}{
			{7, []Cursor{{101, 0}, {201, 0}}}, // another community's channel
			{7, []Cursor{{999, 0}}},           // unknown channel
			{8, []Cursor{{101, 0}}},           // member without PermRead
			{9, []Cursor{{101, 0}}},           // no membership
		} {
			if pages, err := s.Sync(ctx, tc.user, tc.cursors, limits); !errors.Is(err, ErrForbidden) || pages != nil {
				t.Fatalf("user %d %v: %v %v, want ErrForbidden", tc.user, tc.cursors, pages, err)
			}
		}
	})

	t.Run("sync pages", func(t *testing.T) {
		pages, err := s.Sync(ctx, 7, []Cursor{{102, 0}, {101, 0}, {103, 0}}, limits)
		if err != nil {
			t.Fatal(err)
		}
		if len(pages) != 3 || pages[0].GetChannelId() != 102 || pages[1].GetChannelId() != 101 || pages[2].GetChannelId() != 103 {
			t.Fatalf("pages not in cursor order: %v", pages)
		}
		page := pages[0].GetMessages()
		if len(page) != PageSize || !pages[0].GetHasMore() {
			t.Fatalf("#general page %d has_more=%v", len(page), pages[0].GetHasMore())
		}
		for i, m := range page {
			if m.GetId() != ids[i] || m.GetChannelId() != 102 {
				t.Fatalf("message %d id %d, want %d ascending", i, m.GetId(), ids[i])
			}
		}
		if w := pages[1]; len(w.GetMessages()) != 1 || w.GetHasMore() || w.GetMessages()[0].GetAuthorHandle() != "jsr_system" {
			t.Fatalf("#welcome %v", w)
		}
		if len(pages[2].GetMessages()) != 0 || pages[2].GetHasMore() {
			t.Fatalf("empty channel %v", pages[2])
		}

		m := page[2]
		if m.GetBody() != "hello 3" || m.GetReplyToId() != ids[0] || len(m.GetMentions()) != 2 || m.GetEditedAtMs() == 0 ||
			m.GetAuthorDisplayName() != "Jamshedpur Tech" || m.GetClientNonce() != "00000000-0000-4000-8000-000000000012" ||
			m.GetCreatedAtMs() != snowflake.ExtractTime(rich).UnixMilli() {
			t.Fatalf("rich message %v", m)
		}
		if len(m.GetAttachments()) != 1 || m.GetAttachments()[0].GetObjectKey() != "u/1/a.webp" || m.GetAttachments()[0].GetWidth() != 64 {
			t.Fatalf("attachments %v", m.GetAttachments())
		}
		// Reactions inserted in one statement share created_at, so compare
		// without relying on order.
		r := map[string]*jsrv1.ReactionCount{}
		for _, rc := range m.GetReactions() {
			r[rc.GetEmoji()] = rc
		}
		if len(r) != 2 || r["🔥"].GetCount() != 2 || !r["🔥"].GetReactedByMe() ||
			r["👍"].GetCount() != 1 || r["👍"].GetReactedByMe() {
			t.Fatalf("reactions %v", m.GetReactions())
		}
		tomb := page[49]
		if !tomb.GetDeleted() || tomb.GetBody() != "" || len(tomb.GetReactions()) != 0 {
			t.Fatalf("tombstone %v", tomb)
		}

		pages, err = s.Sync(ctx, 7, []Cursor{{102, ids[99]}}, limits)
		if err != nil || len(pages[0].GetMessages()) != 5 || pages[0].GetHasMore() ||
			pages[0].GetMessages()[0].GetId() != ids[100] || pages[0].GetMessages()[0].GetAuthorHandle() != "dev" {
			t.Fatalf("resume: %v %v", pages, err)
		}

		// A byte budget smaller than one message still makes progress.
		pages, err = s.Sync(ctx, 7, []Cursor{{102, 0}, {101, 0}}, PageLimits{Messages: PageSize, Bytes: 1})
		if err != nil || len(pages[0].GetMessages()) != 1 || !pages[0].GetHasMore() ||
			len(pages[1].GetMessages()) != 1 || pages[1].GetHasMore() {
			t.Fatalf("byte budget: %v %v", pages, err)
		}
	})

	// Regression for the authorization/read race: revoke the caller's
	// membership and post a new message after the permission check but
	// before the page is read. The sync must answer from the snapshot it
	// authorized against, and the next sync must be forbidden.
	t.Run("sync snapshot survives revocation", func(t *testing.T) {
		late, err := gen.Next()
		if err != nil {
			t.Fatal(err)
		}
		hooked := NewPGStore(&hookDB{pool: pool, beforeSecond: func() {
			mustExec(t, pool, `UPDATE memberships SET role_bits = 0 WHERE community_id = 10 AND user_id = 7`)
			mustExec(t, pool, `INSERT INTO messages (id, channel_id, author_id, client_nonce, body)
				VALUES ($1, 102, 1, '00000000-0000-4000-8000-0000000000ff', 'after revocation')`, late)
		}})
		pages, err := hooked.Sync(ctx, 7, []Cursor{{102, ids[99]}}, limits)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range pages[0].GetMessages() {
			if m.GetId() == late || m.GetBody() == "after revocation" {
				t.Fatal("sync returned a message written after the caller's membership was revoked")
			}
		}
		if len(pages[0].GetMessages()) != 5 {
			t.Fatalf("snapshot page %d messages, want 5", len(pages[0].GetMessages()))
		}
		if _, err := s.Sync(ctx, 7, []Cursor{{102, ids[99]}}, limits); !errors.Is(err, ErrForbidden) {
			t.Fatalf("after revocation: %v, want ErrForbidden", err)
		}
	})
}

// hookDB runs beforeSecond just before the second statement of each
// transaction, from another connection, to inject a concurrent write.
type hookDB struct {
	pool         *pgxpool.Pool
	beforeSecond func()
}

func (h *hookDB) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	tx, err := h.pool.BeginTx(ctx, opts)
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
