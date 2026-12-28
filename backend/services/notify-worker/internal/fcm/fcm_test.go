package fcm

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

func pkcs8PEM(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func credsJSON(t *testing.T, tokenURI, project string) []byte {
	t.Helper()
	b, _ := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     project,
		"private_key_id": "kid-123",
		"private_key":    pkcs8PEM(t, testKey()),
		"client_email":   "push@jsr-test.iam.gserviceaccount.com",
		"token_uri":      tokenURI,
	})
	return b
}

// fakeGoogle serves both the OAuth2 token endpoint and the FCM v1 API.
type fakeGoogle struct {
	t   *testing.T
	srv *httptest.Server

	exchanges atomic.Int32
	tokenTTL  int64
	tokenFail int // HTTP status to fail token exchange with (0 = OK)

	mu       sync.Mutex
	sends    []map[string]any
	auths    []string
	paths    []string
	respond  func(token string, n int) (int, string) // per-send response
	sendSeen int
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	f := &fakeGoogle{t: t, tokenTTL: 3600}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGoogle) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/token":
		n := f.exchanges.Add(1)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		if r.Form.Get("grant_type") != jwtBearerGrant {
			http.Error(w, "bad grant", 400)
			return
		}
		f.verifyAssertion(r.Form.Get("assertion"))
		if f.tokenFail != 0 {
			w.WriteHeader(f.tokenFail)
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"Invalid JWT"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at-" + string(rune('0'+n)), "expires_in": f.tokenTTL, "token_type": "Bearer",
		})
	case strings.HasSuffix(r.URL.Path, "/messages:send"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.sends = append(f.sends, body)
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.paths = append(f.paths, r.URL.Path)
		f.sendSeen++
		n := f.sendSeen
		respond := f.respond
		f.mu.Unlock()
		status, resp := http.StatusOK, `{"name":"projects/p/messages/1"}`
		if respond != nil {
			msg := body["message"].(map[string]any)
			status, resp = respond(msg["token"].(string), n)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, resp)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeGoogle) setRespond(fn func(token string, n int) (int, string)) {
	f.mu.Lock()
	f.respond = fn
	f.mu.Unlock()
}

func (f *fakeGoogle) verifyAssertion(jwt string) {
	t := f.t
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Errorf("assertion has %d parts", len(parts))
		return
	}
	dec := base64.RawURLEncoding
	hdr, _ := dec.DecodeString(parts[0])
	cl, _ := dec.DecodeString(parts[1])
	sig, _ := dec.DecodeString(parts[2])
	var h map[string]string
	var c map[string]any
	_ = json.Unmarshal(hdr, &h)
	_ = json.Unmarshal(cl, &c)
	if h["alg"] != "RS256" || h["typ"] != "JWT" || h["kid"] != "kid-123" {
		t.Errorf("header = %v", h)
	}
	if c["iss"] != "push@jsr-test.iam.gserviceaccount.com" || c["scope"] != Scope ||
		c["aud"] != f.srv.URL+"/token" {
		t.Errorf("claims = %v", c)
	}
	if exp, iat := c["exp"].(float64), c["iat"].(float64); exp-iat != 3600 {
		t.Errorf("exp-iat = %v", exp-iat)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&testKey().PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		t.Errorf("assertion signature: %v", err)
	}
}

func (f *fakeGoogle) sender(t *testing.T, opts ...Option) *HTTPSender {
	t.Helper()
	opts = append([]Option{WithEndpoint(f.srv.URL), WithHTTPClient(f.srv.Client())}, opts...)
	s, err := NewHTTPSender(credsJSON(t, f.srv.URL+"/token", "jsr-prod"), "", opts...)
	if err != nil {
		t.Fatalf("NewHTTPSender: %v", err)
	}
	return s
}

func TestHTTPSenderSendsDataOnlyV1Message(t *testing.T) {
	g := newFakeGoogle(t)
	s := g.sender(t)
	data := map[string]string{"type": "mention", "count": "8", "channel_id": "10"}
	if err := s.Send(context.Background(), Message{Token: "tok-A", Data: data, CollapseKey: "c10"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(g.sends) != 1 {
		t.Fatalf("sends = %d", len(g.sends))
	}
	if g.paths[0] != "/v1/projects/jsr-prod/messages:send" {
		t.Fatalf("path = %s", g.paths[0])
	}
	if g.auths[0] != "Bearer at-1" {
		t.Fatalf("auth = %q", g.auths[0])
	}
	msg := g.sends[0]["message"].(map[string]any)
	if _, has := msg["notification"]; has {
		t.Fatal("message must be data-only (no notification block)")
	}
	if msg["token"] != "tok-A" {
		t.Fatalf("token = %v", msg["token"])
	}
	gotData := msg["data"].(map[string]any)
	if len(gotData) != 3 || gotData["count"] != "8" || gotData["type"] != "mention" {
		t.Fatalf("data = %v", gotData)
	}
	android := msg["android"].(map[string]any)
	if android["priority"] != "HIGH" || android["collapse_key"] != "c10" || android["ttl"] != "86400s" {
		t.Fatalf("android = %v", android)
	}
}

func TestHTTPSenderCachesAndRefreshesToken(t *testing.T) {
	g := newFakeGoogle(t)
	now := time.Unix(1_800_000_000, 0)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s := g.sender(t, WithClock(clock))

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := s.Send(context.Background(), Message{Token: "t", TTL: time.Minute}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := g.exchanges.Load(); n != 1 {
		t.Fatalf("exchanges = %d, want 1 (cached, single-flight)", n)
	}
	if ttl := g.sends[0]["message"].(map[string]any)["android"].(map[string]any)["ttl"]; ttl != "60s" {
		t.Fatalf("ttl = %v", ttl)
	}

	mu.Lock()
	now = now.Add(time.Hour - tokenRefreshSkew) // inside the refresh skew
	mu.Unlock()
	if err := s.Send(context.Background(), Message{Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if n := g.exchanges.Load(); n != 2 {
		t.Fatalf("exchanges = %d, want 2 after expiry", n)
	}
	if last := g.auths[len(g.auths)-1]; last != "Bearer at-2" {
		t.Fatalf("auth after refresh = %q", last)
	}
}

func TestHTTPSenderRetriesOnceOn401(t *testing.T) {
	g := newFakeGoogle(t)
	g.setRespond(func(_ string, n int) (int, string) {
		if n == 1 {
			return 401, `{"error":{"code":401,"status":"UNAUTHENTICATED","message":"expired"}}`
		}
		return 200, `{}`
	})
	s := g.sender(t)
	if err := s.Send(context.Background(), Message{Token: "t"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if g.exchanges.Load() != 2 || g.auths[1] != "Bearer at-2" {
		t.Fatalf("exchanges=%d auths=%v", g.exchanges.Load(), g.auths)
	}

	// A persistent 401 is returned after one retry.
	g.setRespond(func(string, int) (int, string) {
		return 401, `{"error":{"code":401,"status":"UNAUTHENTICATED","message":"nope"}}`
	})
	err := s.Send(context.Background(), Message{Token: "t"})
	var fe *Error
	if !errors.As(err, &fe) || fe.HTTPStatus != 401 || errors.Is(err, ErrRetryable) {
		t.Fatalf("err = %v", err)
	}
}

func TestHTTPSenderErrorClassification(t *testing.T) {
	cases := []struct {
		name         string
		status       int
		body         string
		unregistered bool
		retryable    bool
	}{
		{"unregistered", 404, `{"error":{"code":404,"message":"Requested entity was not found.","status":"NOT_FOUND",
			"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`, true, false},
		{"invalid argument", 400, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad",
			"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"INVALID_ARGUMENT"}]}}`, false, false},
		{"quota", 429, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED",
			"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"QUOTA_EXCEEDED"}]}}`, false, true},
		{"unavailable", 503, `{"error":{"code":503,"status":"UNAVAILABLE"}}`, false, true},
		{"garbage body", 500, `<html>`, false, true},
		{"other detail type ignored", 404, `{"error":{"code":404,"status":"NOT_FOUND",
			"details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","errorCode":"UNREGISTERED"}]}}`, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newFakeGoogle(t)
			g.setRespond(func(string, int) (int, string) { return tc.status, tc.body })
			err := g.sender(t).Send(context.Background(), Message{Token: "t"})
			if err == nil {
				t.Fatal("want error")
			}
			if errors.Is(err, ErrUnregistered) != tc.unregistered || errors.Is(err, ErrRetryable) != tc.retryable {
				t.Fatalf("err = %v unregistered=%v retryable=%v", err, errors.Is(err, ErrUnregistered), errors.Is(err, ErrRetryable))
			}
			if !strings.Contains(err.Error(), "http ") {
				t.Fatalf("error text = %q", err)
			}
		})
	}
}

func TestHTTPSenderTokenExchangeErrors(t *testing.T) {
	for _, tc := range []struct {
		status    int
		retryable bool
	}{{400, false}, {500, true}} {
		g := newFakeGoogle(t)
		g.tokenFail = tc.status
		err := g.sender(t).Send(context.Background(), Message{Token: "t"})
		var fe *Error
		if !errors.As(err, &fe) || fe.HTTPStatus != tc.status || errors.Is(err, ErrRetryable) != tc.retryable {
			t.Fatalf("status %d: err = %v", tc.status, err)
		}
		if !strings.Contains(err.Error(), "invalid_grant") || len(g.sends) != 0 {
			t.Fatalf("err = %v sends = %d", err, len(g.sends))
		}
	}
}

func TestHTTPSenderMalformedTokenResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"expires_in":10}`)
	}))
	defer srv.Close()
	s, err := NewHTTPSender(credsJSON(t, srv.URL, "p"), "", WithEndpoint(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), Message{Token: "t"}); err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("err = %v", err)
	}
}

func TestHTTPSenderNetworkErrorsAreRetryable(t *testing.T) {
	g := newFakeGoogle(t)
	s := g.sender(t)
	if err := s.Send(context.Background(), Message{Token: "t"}); err != nil {
		t.Fatal(err) // token now cached
	}
	g.srv.Close()
	if err := s.Send(context.Background(), Message{Token: "t"}); !errors.Is(err, ErrRetryable) {
		t.Fatalf("send network err = %v", err)
	}

	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	s2, err := NewHTTPSender(credsJSON(t, dead.URL+"/token", "p"), "", WithEndpoint(dead.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Send(context.Background(), Message{Token: "t"}); !errors.Is(err, ErrRetryable) {
		t.Fatalf("token network err = %v", err)
	}
}

func TestNewHTTPSenderValidation(t *testing.T) {
	good := credsJSON(t, "", "from-key")
	s, err := NewHTTPSender(good, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.sendURL != DefaultEndpoint+"/v1/projects/from-key/messages:send" || s.tokens.tokenURL != DefaultTokenURL {
		t.Fatalf("sendURL=%s tokenURL=%s", s.sendURL, s.tokens.tokenURL)
	}
	if s, _ := NewHTTPSender(good, "override"); !strings.Contains(s.sendURL, "/projects/override/") {
		t.Fatalf("override ignored: %s", s.sendURL)
	}

	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pkcs1 := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(testKey())}))
	mk := func(mut func(m map[string]string)) []byte {
		m := map[string]string{"type": "service_account", "client_email": "a@b", "private_key": pkcs8PEM(t, testKey())}
		mut(m)
		b, _ := json.Marshal(m)
		return b
	}
	if _, err := NewHTTPSender(mk(func(m map[string]string) { m["private_key"] = pkcs1 }), "p"); err != nil {
		t.Fatalf("PKCS#1 key rejected: %v", err)
	}
	bad := map[string][]byte{
		"not json":   []byte("{"),
		"wrong type": mk(func(m map[string]string) { m["type"] = "authorized_user" }),
		"no email":   mk(func(m map[string]string) { delete(m, "client_email") }),
		"no key":     mk(func(m map[string]string) { delete(m, "private_key") }),
		"not pem":    mk(func(m map[string]string) { m["private_key"] = "abc" }),
		"garbage der": mk(func(m map[string]string) {
			m["private_key"] = "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"
		}),
		"ec key":       mk(func(m map[string]string) { m["private_key"] = pkcs8PEM(t, ecKey) }),
		"no project":   mk(func(map[string]string) {}),
		"empty object": []byte(`{}`),
	}
	for name, raw := range bad {
		if _, err := NewHTTPSender(raw, ""); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func envFunc(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestNewFromEnvSelectsAdapter(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))

	s, real, err := NewFromEnv(envFunc(nil), log)
	if _, ok := s.(*DevLogSender); !ok || real || err != nil {
		t.Fatalf("unset env: %T real=%v err=%v", s, real, err)
	}
	s, real, err = NewFromEnv(envFunc(map[string]string{EnvProjectID: "p"}), log)
	if _, ok := s.(*DevLogSender); !ok || real || err != nil || !strings.Contains(logs.String(), "FCM_PROJECT_ID set without") {
		t.Fatalf("project only: %T real=%v err=%v logs=%s", s, real, err, logs.String())
	}

	creds := string(credsJSON(t, "", "key-proj"))
	s, real, err = NewFromEnv(envFunc(map[string]string{EnvCredentials: "  " + creds + "\n", EnvProjectID: "env-proj"}), log)
	hs, ok := s.(*HTTPSender)
	if !ok || !real || err != nil || !strings.Contains(hs.sendURL, "/projects/env-proj/") {
		t.Fatalf("inline creds: %T real=%v err=%v", s, real, err)
	}

	path := filepath.Join(t.TempDir(), "sa.json")
	if err := os.WriteFile(path, []byte(creds), 0o600); err != nil {
		t.Fatal(err)
	}
	s, real, err = NewFromEnv(envFunc(map[string]string{EnvCredentials: path}), log)
	if hs, ok := s.(*HTTPSender); !ok || !real || err != nil || !strings.Contains(hs.sendURL, "/projects/key-proj/") {
		t.Fatalf("creds path: %T real=%v err=%v", s, real, err)
	}

	if _, _, err := NewFromEnv(envFunc(map[string]string{EnvCredentials: filepath.Join(t.TempDir(), "missing.json")}), log); err == nil {
		t.Fatal("missing creds file: want error")
	}
	if _, _, err := NewFromEnv(envFunc(map[string]string{EnvCredentials: `{"type":"x"}`}), log); err == nil {
		t.Fatal("invalid creds: want error")
	}
}

func TestDevLogSenderLogsStructuredJSON(t *testing.T) {
	var buf bytes.Buffer
	d := &DevLogSender{Log: slog.New(slog.NewJSONHandler(&buf, nil))}
	err := d.Send(context.Background(), Message{
		Token: "fcm-token-abcdef123456", CollapseKey: "c10",
		Data: map[string]string{"type": "dm", "count": "3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("log is not JSON: %v\n%s", err, buf.String())
	}
	data := rec["data"].(map[string]any)
	if rec["adapter"] != "devlog" || rec["token"] != "...123456" || rec["collapse_key"] != "c10" ||
		data["type"] != "dm" || data["count"] != "3" {
		t.Fatalf("log record = %v", rec)
	}
	if strings.Contains(buf.String(), "fcm-token-abcdef") {
		t.Fatal("full token leaked into logs")
	}
	// A nil logger falls back to slog.Default without panicking.
	if err := (&DevLogSender{}).Send(context.Background(), Message{}); err != nil {
		t.Fatal(err)
	}
}

func TestRedactToken(t *testing.T) {
	for in, want := range map[string]string{"": "", "abc": "***", "abcdef": "******", "abcdefg": "...bcdefg"} {
		if got := RedactToken(in); got != want {
			t.Errorf("RedactToken(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorIs(t *testing.T) {
	e := &Error{HTTPStatus: 404, Status: "NOT_FOUND", ErrorCode: "UNREGISTERED"}
	if !errors.Is(e, ErrUnregistered) || errors.Is(e, ErrRetryable) || errors.Is(e, io.EOF) {
		t.Fatal("Is mismatch")
	}
	if got := (&Error{HTTPStatus: 503, Status: "UNAVAILABLE", Message: "m"}).Error(); got != "fcm: http 503 UNAVAILABLE: m" {
		t.Fatalf("Error() = %q", got)
	}
}

// Ensure the request URL escapes odd project IDs.
func TestSendURLEscapesProject(t *testing.T) {
	s, err := NewHTTPSender(credsJSON(t, "", ""), "a/b")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(s.sendURL, "/projects/"+url.PathEscape("a/b")+"/messages:send") {
		t.Fatalf("sendURL = %s", s.sendURL)
	}
}
