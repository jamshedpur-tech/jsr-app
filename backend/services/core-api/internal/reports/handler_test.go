package reports

import (
	"context"
	"crypto/rand"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jamshedpur-tech/jsr-app/backend/migrations"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/auth"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestReportsRequireValidTargetAndReason(t *testing.T) {
	pub, key, err := pkgauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := pkgauth.NewSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := pkgauth.NewVerifier(pub)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := signer.SignAccessToken(pkgauth.Claims{UserID: 1, DeviceID: "phone"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	h := auth.RequireAuth(verifier)(Handler{})
	for _, body := range []string{`{"reason":1}`, `{"reason":0,"targetUserId":42}`, `{"reason":6,"messageId":1001}`, `{"reason":1,"channelId":-1}`,
		`{"reason":1,"mapPinId":-1}`, `{"reason":6,"mapPinId":2001}`, `{"reason":0,"mapPinId":2001}`} {
		req := httptest.NewRequest("POST", "/v1/reports", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 400 {
			t.Errorf("%s: got %d", body, w.Code)
		}
	}
}

// livePool creates a throwaway database on the server at
// JSR_TEST_DATABASE_URL, applies the embedded migrations and drops it when
// the test ends.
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
	name := "jsr_test_reports_" + strings.ToLower(rand.Text()[:10])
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

func TestMapPinReportsLive(t *testing.T) {
	pool := livePool(t)
	ids, err := snowflake.New(1)
	if err != nil {
		t.Fatal(err)
	}
	pub, key, err := pkgauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := pkgauth.NewSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := pkgauth.NewVerifier(pub)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := signer.SignAccessToken(pkgauth.Claims{UserID: 77, DeviceID: "phone"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	h := auth.RequireAuth(verifier)(Handler{DB: pool, IDs: ids})

	// Seeded pin 2001 is authored by jsr_system (user 1). Pin 999 does not
	// exist: the report is still filed, so pins cannot be probed.
	for _, tc := range []struct {
		body       string
		wantTarget int64 // 0 = NULL
	}{
		{`{"reason":1,"mapPinId":2001}`, 1},
		{`{"reason":2,"mapPinId":2001,"targetUserId":42}`, 42},
		{`{"reason":3,"mapPinId":999}`, 0},
	} {
		req := httptest.NewRequest("POST", "/v1/reports", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 201 {
			t.Fatalf("%s: got %d %s", tc.body, w.Code, w.Body)
		}
		var resp pb.ReportResponse
		if err := protojson.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		var target, pin *int64
		if err := pool.QueryRow(context.Background(),
			`SELECT target_user_id, map_pin_id FROM reports WHERE id = $1 AND reporter_id = 77`, resp.ReportId).Scan(&target, &pin); err != nil {
			t.Fatalf("%s: %v", tc.body, err)
		}
		got := int64(0)
		if target != nil {
			got = *target
		}
		if got != tc.wantTarget || pin == nil {
			t.Errorf("%s: target %v pin %v", tc.body, target, pin)
		}
	}
}
