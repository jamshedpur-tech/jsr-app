package auth

import (
	"context"
	"net/http"
	"strings"

	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"google.golang.org/protobuf/proto"
)

type claimsKey struct{}

func ClaimsFromContext(ctx context.Context) (pkgauth.Claims, bool) {
	c, ok := ctx.Value(claimsKey{}).(pkgauth.Claims)
	return c, ok
}

func RequireAuth(verifier *pkgauth.Verifier) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
			if len(r.Header.Values("Authorization")) == 1 && strings.EqualFold(scheme, "Bearer") {
				if c, err := verifier.VerifyAccessToken(token); err == nil {
					next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), claimsKey{}, c)))
					return
				}
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			unauthorized(w)
		})
	}
}

func unauthorized(w http.ResponseWriter) {
	httpx.WriteError(w, 401, "unauthorized", "invalid credentials")
}

func ReadRequest(w http.ResponseWriter, r *http.Request, msg proto.Message) bool {
	w.Header().Set("Cache-Control", "no-store")
	if err := httpx.ReadProto(r, msg, 16384); err != nil {
		status, code := httpx.ReadErrorStatus(err)
		httpx.WriteError(w, status, code, "invalid request body")
		return false
	}
	return true
}
