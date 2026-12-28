package reports

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/auth"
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
	for _, body := range []string{`{"reason":1}`, `{"reason":0,"targetUserId":42}`, `{"reason":6,"messageId":1001}`, `{"reason":1,"channelId":-1}`} {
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
