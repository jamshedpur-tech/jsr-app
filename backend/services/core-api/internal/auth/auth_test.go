package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
)

func testSigner(t *testing.T) *pkgauth.Signer {
	t.Helper()
	_, key, err := pkgauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	s, err := pkgauth.NewSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRequireAuth(t *testing.T) {
	s := testSigner(t)
	v, err := pkgauth.NewVerifier(s.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := s.SignAccessToken(pkgauth.Claims{UserID: 42, DeviceID: "phone", Handle: "abc"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ClaimsFromContext(t.Context()); ok {
		t.Fatal("unexpected claims")
	}
	handler := RequireAuth(v)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := ClaimsFromContext(r.Context())
		if !ok || c.UserID != 42 || c.DeviceID != "phone" || c.Handle != "abc" {
			t.Error("wrong claims")
		}
		w.WriteHeader(204)
	}))
	for header, want := range map[string]int{"": 401, "Basic " + token: 401, "Bearer junk": 401, "Bearer " + token + " extra": 401, "Bearer " + token: 204, "bearer " + token: 204} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", header)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("status %d want %d", w.Code, want)
		}
	}
}

func TestDevGuards(t *testing.T) {
	h := Handler{}
	for _, env := range []string{"prod", "production", "", "dev"} {
		h.Config.AppEnv = env
		id, err := h.googleIdentity(t.Context(), "dev:QA@example.org:Tester")
		if env == "dev" {
			if err != nil || id.Email != "qa@example.org" || id.Name != "Tester" {
				t.Fatal(id, err)
			}
		} else if err == nil {
			t.Fatalf("dev token accepted in %q", env)
		}
		result, err := h.deliver(t.Context(), "qa@example.org", "004321")
		if env == "dev" {
			if err != nil || result.GetDevOtpHint() != "004321" {
				t.Fatal("missing dev hint")
			}
		} else if err == nil || result.DevOtpHint != nil {
			t.Fatal("unsafe OTP fallback")
		}
	}
}

func TestGoogleSignedClaims(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	g := Google{ClientID: "app", keys: map[string]*rsa.PublicKey{"test": &key.PublicKey}, until: time.Now().Add(time.Hour)}
	enc := base64.RawURLEncoding.EncodeToString
	now := time.Now().Unix()
	for field, value := range map[string]any{"valid": true, "iss": "other", "aud": "other", "email_verified": false, "exp": now - 1, "sub": "", "email": "test@example.com"} {
		claims := map[string]any{"iss": "https://accounts.google.com", "aud": "app", "email_verified": true, "email": "test@gmail.com", "exp": now + 300, "iat": now, "sub": "123"}
		claims[field] = value
		payload, _ := json.Marshal(claims)
		data := enc([]byte(`{"alg":"RS256","kid":"test"}`)) + "." + enc(payload)
		digest := sha256.Sum256([]byte(data))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		_, err = g.Verify(t.Context(), data+"."+enc(sig))
		if (err == nil) != (field == "valid") {
			t.Errorf("%s: %v", field, err)
		}
		sig[0] ^= 1
		if _, err = g.Verify(t.Context(), data+"."+enc(sig)); err == nil {
			t.Fatal("bad signature accepted")
		}
	}
}

type rowFunc func(...any) error

func (f rowFunc) Scan(dst ...any) error { return f(dst...) }

type fakeTx struct {
	pgx.Tx
	newUserID, memberID, roleBits int64
	attempts                      int
	expired, revoked, committed   bool
	update                        string
	arg                           any
}

func (f *fakeTx) Begin(context.Context) (pgx.Tx, error) { return f, nil }

func (f *fakeTx) Commit(context.Context) error { f.committed = true; return nil }

func (f *fakeTx) Rollback(context.Context) error { return nil }

func (f *fakeTx) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	return rowFunc(func(dst ...any) error {
		switch {
		case strings.HasPrefix(query, "SELECT user_id FROM auth_identities"):
			return pgx.ErrNoRows
		case strings.HasPrefix(query, "INSERT INTO auth_identities"):
			*dst[0].(*int64) = f.newUserID
		case strings.Contains(query, "email_otps"):
			*dst[0].(*[]byte) = pkgauth.HashToken("012345")
			*dst[1].(*int) = f.attempts
			*dst[2].(*bool) = f.expired
		case strings.Contains(query, "SELECT family_id"):
			*dst[0].(*int64) = 77
		default:
			*dst[0].(*int64) = 12
			*dst[1].(*string) = "phone"
			*dst[2].(*bool) = f.revoked
			*dst[3].(*bool) = f.expired
		}
		return nil
	})
}

func (f *fakeTx) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	switch {
	case strings.HasPrefix(query, "INSERT INTO users"):
		f.newUserID = args[0].(int64)
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	case strings.HasPrefix(query, "INSERT INTO memberships"):
		f.memberID = args[0].(int64)
		f.roleBits = args[1].(int64)
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	}
	f.update = query
	f.arg = args[0]
	return pgconn.CommandTag{}, nil
}

func TestNewAccountJoinsAsMember(t *testing.T) {
	ids, err := snowflake.New(1)
	if err != nil {
		t.Fatal(err)
	}
	h := Handler{IDs: ids}
	tx := &fakeTx{}
	uid, err := h.account(t.Context(), tx, 1, "subject", "new@example.org", "New User")
	if err != nil {
		t.Fatal(err)
	}
	if tx.memberID != uid || tx.roleBits != int64(rbac.RoleMember) {
		t.Fatalf("membership = (%d, %d), want (%d, %d)", tx.memberID, tx.roleBits, uid, rbac.RoleMember)
	}
}

func TestOTPAttemptsAndExpiry(t *testing.T) {
	for _, tc := range []struct {
		attempts     int
		expired      bool
		code, update string
		ok           bool
	}{
		{0, true, "012345", "", false}, {5, false, "012345", "", false},
		{4, false, "012344", "UPDATE email_otps SET attempts=attempts+1", false},
		{4, false, "012345", "DELETE FROM email_otps", true},
	} {
		tx := &fakeTx{attempts: tc.attempts, expired: tc.expired}
		ok, err := consumeOTP(t.Context(), tx, "qa@example.org", tc.code)
		if err != nil || ok != tc.ok || !strings.HasPrefix(tx.update, tc.update) || (tc.update == "" && tx.update != "") {
			t.Errorf("%+v: %v %v %s", tc, ok, err, tx.update)
		}
	}
}

func TestReuseCommitsFamilyRevocation(t *testing.T) {
	tx := &fakeTx{revoked: true, expired: true}
	h := Handler{DB: tx}
	r := httptest.NewRequest("POST", "/v1/auth/refresh", strings.NewReader(`{"refreshToken":"used","deviceId":"different"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.refresh(w, r)
	if w.Code != 401 || !tx.committed || tx.arg != int64(77) || !strings.Contains(tx.update, "WHERE family_id=$1") {
		t.Fatalf("status %d tx %+v", w.Code, tx)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProdResendNoHint(t *testing.T) {
	original := providerClient
	t.Cleanup(func() { providerClient = original })
	called := false
	providerClient = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		called = true
		var msg struct{ Text string }
		if r.URL.String() != "https://api.resend.com/emails" || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&msg) != nil || !strings.Contains(msg.Text, "012345") {
			t.Error("wrong resend request")
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	h := Handler{}
	h.Config.AppEnv = "prod"
	h.Config.ResendAPIKey = "test"
	result, err := h.deliver(t.Context(), "qa@example.org", "012345")
	if err != nil || !called || result.GetDevOtpHint() != "" || result.DevOtpHint != nil {
		t.Fatal("prod hint or delivery failure", err)
	}
}
