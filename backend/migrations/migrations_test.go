package migrations

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// Set TEST_DATABASE_URL to a PostgreSQL database with permission to create schemas.
func TestMigrations(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL for PostgreSQL integration tests")
	}
	ctx := t.Context()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("migrations_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	defer exec("DROP SCHEMA " + schema + " CASCADE")
	exec("SET search_path TO " + schema)
	exec("SET TIME ZONE 'Asia/Kolkata'")
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}

	seed, err := FS.ReadFile("00003_seed_jamshedpur_defaults.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(seed), "-- +goose Down")
	exec(up)
	var welcomes int
	err = db.QueryRowContext(ctx, `SELECT count(*) FROM communities c
        JOIN channels ch ON ch.community_id = c.id
        JOIN messages m ON m.channel_id = ch.id AND m.id = ch.last_message_id
        JOIN users u ON u.id = m.author_id
        WHERE c.is_public AND ch.name = 'welcome' AND u.handle = 'jsr_system'`).Scan(&welcomes)
	if err != nil || welcomes != 3 {
		t.Fatalf("got %d welcomes, want 3 (err %v)", welcomes, err)
	}

	mapPins := func(stage string) {
		t.Helper()
		var pins int
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM map_pins p
            JOIN users u ON u.id = p.author_id
            WHERE p.id BETWEEN 2001 AND 2008 AND u.handle = 'jsr_system'
              AND p.category = 3 AND p.expires_at IS NULL AND p.starts_at IS NULL
              AND p.deleted_at IS NULL AND p.removal_reason = 0 AND p.version = 1
              AND p.created_at = TIMESTAMPTZ '2026-01-01 00:00:00+00'
              AND p.updated_at = TIMESTAMPTZ '2026-01-01 00:00:00+00'`).Scan(&pins)
		if err != nil || pins != 8 {
			t.Fatalf("%s: got %d seeded map pins, want 8 (err %v)", stage, pins, err)
		}
		var total int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM map_pins").Scan(&total); err != nil || total != 8 {
			t.Fatalf("%s: got %d map pins in total, want 8 (err %v)", stage, total, err)
		}
	}
	mapPins("after up")
	mapSQL, err := FS.ReadFile("00004_map_pins.sql")
	if err != nil {
		t.Fatal(err)
	}
	mapUp, _, _ := strings.Cut(string(mapSQL), "-- +goose Down")
	_, mapSeed, ok := strings.Cut(mapUp, "INSERT INTO map_pins")
	if !ok {
		t.Fatal("00004 has no map_pins seed")
	}
	exec("INSERT INTO map_pins" + mapSeed)
	mapPins("after re-seed")
	var platformRole int
	err = db.QueryRowContext(ctx, "SELECT platform_role FROM users WHERE id = 1").Scan(&platformRole)
	if err != nil || platformRole != 0 {
		t.Fatalf("jsr_system platform_role = %d, want 0 (err %v)", platformRole, err)
	}

	check := func(id int64, want string) {
		t.Helper()
		var got string
		err := db.QueryRowContext(ctx, `INSERT INTO messages (id, channel_id, author_id, client_nonce, body)
            VALUES ($1, 999, 1, gen_random_uuid(), 'boundary') RETURNING tableoid::regclass::text`, id).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("id %d routed to %q, want %q (err %v)", id, got, want, err)
		}
	}
	epoch := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	boundary := func(month int) int64 {
		return (epoch.AddDate(0, month, 0).UnixMilli() - epoch.UnixMilli()) << 22
	}
	for i := range 48 {
		name := epoch.AddDate(0, i, 0).Format("messages_2006_01")
		check(boundary(i), name)
		check(boundary(i+1)-1, name)
	}
	check(boundary(48), "messages_default")
	check(boundary(49), "messages_default")
	exec("SELECT ensure_message_partition(2030, 1)")
	exec("SELECT ensure_message_partition(2030, 1)")
	var moved int
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM messages_2030_01 WHERE id = $1", boundary(48)).Scan(&moved)
	if err != nil || moved != 1 {
		t.Fatalf("got %d moved messages, want 1 (err %v)", moved, err)
	}
	check(boundary(49)-1, "messages_2030_01")
	exec("DELETE FROM messages WHERE channel_id = 999")
	provider, err := goose.NewProvider(goose.DialectPostgres, db, FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 3); err != nil {
		t.Fatal(err)
	}
	var leftovers int
	err = db.QueryRowContext(ctx, `SELECT
            (SELECT count(*) FROM information_schema.tables
              WHERE table_schema = $1 AND table_name IN ('map_pins', 'map_pin_votes')) +
            (SELECT count(*) FROM information_schema.columns
              WHERE table_schema = $1 AND ((table_name = 'users' AND column_name = 'platform_role')
                 OR (table_name = 'reports' AND column_name = 'map_pin_id'))) +
            (SELECT count(*) FROM pg_indexes WHERE schemaname = $1 AND indexname = 'idx_reports_map_pin')`,
		schema).Scan(&leftovers)
	if err != nil || leftovers != 0 {
		t.Fatalf("00004 down left %d objects behind (err %v)", leftovers, err)
	}
	if _, err := provider.DownTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	mapPins("after down and up")
}
