package s3signer

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func client(t *testing.T, endpoint string) *Client {
	t.Helper()
	t.Setenv("R2_ENDPOINT", endpoint)
	t.Setenv("R2_BUCKET", "media")
	t.Setenv("R2_ACCESS_KEY_ID", "example")
	t.Setenv("R2_SECRET_ACCESS_KEY", "fixture")
	t.Setenv("R2_REGION", "")
	c, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSigV4(t *testing.T) {
	t.Setenv("R2_FORCE_PATH_STYLE", "false")
	t.Setenv("R2_PUBLIC_ENDPOINT", "")
	t.Setenv("R2_PUBLIC_BASE_URL", "https://cdn.example/images/")
	c := client(t, "https://account.r2.cloudflarestorage.com")
	now := time.Date(2026, 1, 2, 3, 4, 5, 123, time.UTC)
	key := "chat/a b+.webp"
	raw, public, expires := c.PresignPut(key, "image/webp", 123, now)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "media.account.r2.cloudflarestorage.com" || u.EscapedPath() != "/chat/a%20b%2B.webp" || public != "https://cdn.example/images/chat/a%20b%2B.webp" || !expires.Equal(now.Truncate(time.Second).Add(time.Minute)) {
		t.Fatal(raw, public, expires)
	}
	q := u.Query()
	for k, v := range map[string]string{"Algorithm": "AWS4-HMAC-SHA256", "Credential": "example/20260102/auto/s3/aws4_request", "Date": "20260102T030405Z", "Expires": "60", "SignedHeaders": "content-length;content-type;host;if-none-match"} {
		if q.Get("X-Amz-"+k) != v {
			t.Errorf("%s: %s", k, raw)
		}
	}
	// Fixed canonical request includes if-none-match:* immediately after host.
	if q.Get("X-Amz-Signature") != "e7f60e8b957560af0003bb596b00711a914ed530ee59e20d7faed3bda7d2eb69" {
		t.Fatal(raw)
	}
	for _, change := range []struct {
		mime string
		size int64
	}{{"image/avif", 123}, {"image/webp", 124}} {
		if changed, _, _ := c.PresignPut(key, change.mime, change.size, now); changed == raw {
			t.Fatal("unsigned header")
		}
	}
}

func TestMinIO(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("X-Amz-Signature") == "" || !strings.HasPrefix(r.URL.Path, "/media/") {
			t.Error(r.URL)
		}
		switch r.URL.Path {
		case "/media/missing":
			w.WriteHeader(404)
		case "/media/error":
			w.WriteHeader(503)
		default:
			if r.Method == "DELETE" {
				w.WriteHeader(204)
				return
			}
			if r.Method != "GET" || r.Header.Get("Range") != "bytes=0-511" {
				t.Error("bad range request")
			}
			io.WriteString(w, strings.Repeat("a", 2048))
		}
	}))
	defer srv.Close()
	t.Setenv("R2_PUBLIC_ENDPOINT", "http://localhost:9000")
	t.Setenv("R2_PUBLIC_BASE_URL", "")
	t.Setenv("R2_FORCE_PATH_STYLE", "true")
	c := client(t, srv.URL)
	raw, public, _ := c.PresignPut("test", "image/avif", 12, time.Now())
	if public != "http://localhost:9000/media/test" || !strings.HasPrefix(raw, public+"?") || !strings.Contains(raw, "us-east-1") {
		t.Fatal(raw)
	}
	ctx := t.Context()
	if b, err := c.GetRange(ctx, "test", 0, 511); err != nil || len(b) != 512 {
		t.Fatal(len(b), err)
	}
	if _, err := c.GetRange(ctx, "missing", 0, 511); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if _, err := c.GetRange(ctx, "error", 0, 511); err == nil || errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if c.DeleteObject(ctx, "missing") != nil || c.DeleteObject(ctx, "test") != nil || c.DeleteObject(ctx, "error") == nil {
		t.Error("delete handling")
	}
}
