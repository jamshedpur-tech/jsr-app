package main

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/s3signer"
	"google.golang.org/protobuf/proto"
)

func testAuth(t *testing.T) (*pkgauth.Verifier, string) {
	t.Helper()
	pub, priv, err := pkgauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := pkgauth.NewSigner(priv)
	verifier, _ := pkgauth.NewVerifier(pub)
	token, _, err := signer.SignAccessToken(pkgauth.Claims{UserID: 1, DeviceID: "test"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return verifier, "Bearer " + token
}

func request(t *testing.T, a api, token, purpose, mime string, size int64) *httptest.ResponseRecorder {
	t.Helper()
	data, err := proto.Marshal(&pb.PresignMediaRequest{Purpose: purpose, ContentLength: size, ContentType: mime})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/v1/media/presign", bytes.NewReader(data))
	r.Header.Set("Authorization", token)
	w := httptest.NewRecorder()
	a.presign(w, r)
	return w
}

func TestPresign(t *testing.T) {
	t.Setenv("R2_ENDPOINT", "http://minio:9000")
	t.Setenv("R2_BUCKET", "media")
	t.Setenv("R2_ACCESS_KEY_ID", "test")
	t.Setenv("R2_SECRET_ACCESS_KEY", "test")
	objects, err := s3signer.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	auth, token := testAuth(t)
	keys := map[string]bool{}
	for _, tc := range []struct {
		token, purpose, mime string
		size                 int64
		status               int
	}{
		{"", "chat", "image/webp", 12, 401}, {"Bearer invalid", "avatar", "image/avif", 12, 401},
		{token, "chat", "image/webp", 2 << 20, 200}, {token, "avatar", "image/avif", 256 << 10, 200},
		{token, "avatar", "image/webp", 256<<10 + 1, 400}, {token, "chat", "image/avif", 2<<20 + 1, 400},
		{token, "chat", "image/png", 10, 400}, {token, "chat", "image/webp", -1, 400},
		{token, "chat", "image/webp", 0, 400}, {token, "other", "image/webp", 1, 400},
		{token, "chat", "image/webp", 12, 503},
	} {
		var inserted string
		a := api{auth, objects, func(_ context.Context, key string, id int64, mime string, n int64) error {
			if id != 1 || n != tc.size || mime != tc.mime || keys[key] || !strings.HasPrefix(key, tc.purpose+"/1/") {
				t.Error("bad reservation")
			}
			keys[key] = true
			inserted = key
			if tc.status == 503 {
				return errors.New("db")
			}
			return nil
		}}
		w := request(t, a, tc.token, tc.purpose, tc.mime, tc.size)
		if w.Code != tc.status || (tc.status < 500 && tc.status != 200 && inserted != "") {
			t.Errorf("%s %s %d: status %d, inserted %q", tc.purpose, tc.mime, tc.size, w.Code, inserted)
		}
		if tc.status == 200 {
			var res pb.PresignMediaResponse
			if proto.Unmarshal(w.Body.Bytes(), &res) != nil || inserted == "" || res.ObjectKey != inserted || !strings.Contains(res.PublicUrl, inserted) || !strings.Contains(res.UploadUrl, inserted) || time.Until(time.UnixMilli(res.ExpiresAtMs)) < 58*time.Second {
				t.Error("bad response")
			}
		}
	}
}
