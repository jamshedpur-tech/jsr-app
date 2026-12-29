package auth

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jamshedpur-tech/jsr-app/backend/migrations"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
	"google.golang.org/protobuf/proto"
)

// Use a disposable database. Each run migrates its own schema.
func TestPostgresAuth(t *testing.T) {
	url := os.Getenv("CORE_API_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set CORE_API_TEST_DATABASE_URL to run PostgreSQL tests")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "auth_test_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	if err = migrations.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	ids, err := snowflake.New(1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	limit, err := httpx.NewMemoryRateLimiter(httpx.Limit{Burst: 1, Interval: time.Minute}, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	h := Handler{DB: pool, IDs: ids, Signer: testSigner(t), OTPRate: limit}
	h.DailyRate, err = httpx.NewMemoryRateLimiter(httpx.Limit{Burst: dailyOTPRequests, Interval: 24 * time.Hour}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Config.AppEnv = "dev"
	mux := http.NewServeMux()
	h.Register(mux)
	post := func(path string, in, out proto.Message, status int) {
		t.Helper()
		b, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/v1/auth/"+path, bytes.NewReader(b)))
		if w.Code != status {
			t.Fatalf("%s: got %d want %d", path, w.Code, status)
		}
		if out != nil {
			if err := proto.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	const email = "qa@example.org"
	req := &pb.OtpRequest{Email: email}
	var hint pb.OtpRequestResponse
	post("otp/request", req, &hint, 200)
	post("otp/request", req, nil, 429)
	verify := &pb.OtpVerifyRequest{Email: email, DeviceId: "phone", Otp: "wrong"}
	for range 4 {
		post("otp/verify", verify, nil, 401)
	}
	now = now.Add(time.Minute)
	post("otp/request", req, &hint, 200)
	post("otp/verify", verify, nil, 401)
	now = now.Add(time.Minute)
	post("otp/request", req, nil, 429)
	verify.Otp = hint.GetDevOtpHint()
	post("otp/verify", verify, nil, 401)
	tag, err := pool.Exec(ctx, "UPDATE email_otps SET expires_at=now() WHERE attempts=5")
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal("failed attempts lost", err)
	}
	post("otp/verify", verify, nil, 401)
	now = now.Add(time.Minute)
	post("otp/request", req, &hint, 200)
	verify.Otp = hint.GetDevOtpHint()
	var first, second pb.AuthTokens
	post("otp/verify", verify, &first, 200)
	post("otp/verify", verify, nil, 401)
	post("google", &pb.GoogleAuthRequest{IdToken: "dev:" + email + ":QA", DeviceId: "phone"}, &second, 200)
	if first.User.Id != second.User.Id || first.RefreshToken == second.RefreshToken {
		t.Fatal("account linking failed")
	}
	var roleBits int64
	if err = pool.QueryRow(ctx, "SELECT role_bits FROM memberships WHERE community_id=10 AND user_id=$1", first.User.Id).Scan(&roleBits); err != nil {
		t.Fatal("membership", err)
	}
	if roleBits != int64(rbac.RoleMember) {
		t.Fatalf("default community role = %d, want %d", roleBits, rbac.RoleMember)
	}
	results := make(chan *pb.AuthTokens, 2)
	for range 2 {
		go func() {
			tok, err := h.rotate(ctx, first.RefreshToken, "phone", false)
			if err != nil {
				t.Error(err)
			}
			results <- tok
		}()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatal("expected exactly one rotation")
	}
	if a == nil {
		a = b
	}
	post("refresh", &pb.RefreshTokenRequest{RefreshToken: a.RefreshToken, DeviceId: "phone"}, nil, 401)
	var fresh pb.AuthTokens
	post("refresh", &pb.RefreshTokenRequest{RefreshToken: second.RefreshToken, DeviceId: "phone"}, &fresh, 200)
	post("logout", &pb.LogoutRequest{RefreshToken: second.RefreshToken, DeviceId: "phone"}, nil, 204)
	post("refresh", &pb.RefreshTokenRequest{RefreshToken: fresh.RefreshToken, DeviceId: "phone"}, nil, 401)
}
