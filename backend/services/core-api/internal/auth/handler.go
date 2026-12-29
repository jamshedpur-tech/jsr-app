package auth

import (
	"context"
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/config"
)

type Handler struct {
	DB interface {
		Begin(context.Context) (pgx.Tx, error)
		Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	}
	IDs       *snowflake.Generator
	Signer    *pkgauth.Signer
	Google    GoogleVerifier
	Config    config.Config
	OTPRate   httpx.RateLimiter
	DailyRate httpx.RateLimiter
}

func (h *Handler) Register(m *http.ServeMux) {
	m.HandleFunc("POST /v1/auth/google", h.google)
	m.HandleFunc("POST /v1/auth/otp/request", h.requestOTP)
	m.HandleFunc("POST /v1/auth/otp/verify", h.verifyOTP)
	m.HandleFunc("POST /v1/auth/refresh", h.refresh)
	m.HandleFunc("POST /v1/auth/logout", h.logout)
}

func normalizeEmail(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s || len(s) > 254 || s == "system@jsr.invalid" {
		return ""
	}
	return s
}

func validDevice(s string) bool {
	return len(s) > 0 && len(s) <= 256 && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

func badRequest(w http.ResponseWriter) {
	httpx.WriteError(w, 400, httpx.CodeBadRequest, "invalid request")
}

func unavailable(w http.ResponseWriter) {
	httpx.WriteError(w, 503, httpx.CodeUnavailable, "authentication unavailable")
}

func (h *Handler) google(w http.ResponseWriter, r *http.Request) {
	var q pb.GoogleAuthRequest
	if !ReadRequest(w, r, &q) {
		return
	}
	if !validDevice(q.DeviceId) {
		badRequest(w)
		return
	}
	id, err := h.googleIdentity(r.Context(), q.IdToken)
	if err != nil && !errors.Is(err, invalid) {
		unavailable(w)
		return
	}
	email := normalizeEmail(id.Email)
	if err != nil || email == "" || id.Subject == "" {
		unauthorized(w)
		return
	}
	h.login(w, r, 1, id.Subject, email, id.Name, q.DeviceId, "")
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request, provider int16, sub, email, name, device, code string) {
	ctx := r.Context()
	var tokens *pb.AuthTokens
	err := pgx.BeginFunc(ctx, h.DB, func(tx pgx.Tx) error {
		if provider == 2 {
			ok, err := consumeOTP(ctx, tx, email, code)
			// A wrong code commits the failed attempt before returning 401.
			if !ok || err != nil {
				return err
			}
		}
		uid, err := h.account(ctx, tx, provider, sub, email, name)
		if err != nil {
			return err
		}
		family, err := h.IDs.Next()
		if err != nil {
			return err
		}
		tokens, err = h.issue(ctx, tx, uid, family, device)
		return err
	})
	respond(w, r, tokens, err)
}

func (h *Handler) account(ctx context.Context, tx pgx.Tx, provider int16, sub, email, name string) (int64, error) {
	var uid int64
	err := tx.QueryRow(ctx, "SELECT user_id FROM auth_identities WHERE provider=$1 AND provider_sub=$2", provider, sub).Scan(&uid)
	if !errors.Is(err, pgx.ErrNoRows) {
		return uid, err
	}
	id, err := h.IDs.Next()
	if err != nil {
		return 0, err
	}
	handle := "u_" + strconv.FormatInt(id, 10)
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 40 || strings.ContainsFunc(name, unicode.IsControl) {
		name = handle
	}
	tag, err := tx.Exec(ctx, `INSERT INTO users(id,handle,display_name,email) VALUES ($1,$2,$3,$4)
 ON CONFLICT(email) DO NOTHING`, id, handle, name, email)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 1 {
		_, err = tx.Exec(ctx, `INSERT INTO memberships(community_id,user_id,role_bits)
 VALUES ((SELECT id FROM communities WHERE slug='jamshedpur-tech'),$1,$2)`, id, int64(rbac.RoleMember))
		if err != nil {
			return 0, err
		}
	}
	// Never move an existing provider subject to another account.
	err = tx.QueryRow(ctx, `INSERT INTO auth_identities(provider,provider_sub,user_id)
 SELECT $1,$2,id FROM users WHERE email=$3
 ON CONFLICT(provider,provider_sub) DO UPDATE SET user_id=auth_identities.user_id
 RETURNING user_id`, provider, sub, email).Scan(&uid)
	return uid, err
}

const ProfileColumns = `id,handle,display_name,coalesce(avatar_key,''),email,verified_badge,created_at`

func ScanProfile(row pgx.Row) (*pb.UserProfile, error) {
	u := new(pb.UserProfile)
	var created time.Time
	err := row.Scan(&u.Id, &u.Handle, &u.DisplayName, &u.AvatarKey, &u.Email, &u.VerifiedBadge, &created)
	u.CreatedAtMs = created.UnixMilli()
	return u, err
}

func (h *Handler) issue(ctx context.Context, tx pgx.Tx, uid, family int64, device string) (*pb.AuthTokens, error) {
	u, err := ScanProfile(tx.QueryRow(ctx, "SELECT "+ProfileColumns+" FROM users WHERE id=$1", uid))
	if err != nil {
		return nil, err
	}
	access, exp, err := h.Signer.SignAccessToken(pkgauth.Claims{UserID: uid, Handle: u.Handle, DeviceID: device}, 15*time.Minute)
	if err != nil {
		return nil, err
	}
	raw, hash, err := pkgauth.GenerateOpaqueToken()
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO refresh_tokens(token_hash,user_id,device_id,family_id,expires_at)
 VALUES($1,$2,$3,$4,now()+interval '30 days')`, hash, uid, device, family)
	if err != nil {
		return nil, err
	}
	return &pb.AuthTokens{AccessToken: access, RefreshToken: raw, AccessExpiresAtMs: exp.UnixMilli(), User: u}, nil
}

func respond(w http.ResponseWriter, r *http.Request, tokens *pb.AuthTokens, err error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, invalid):
		unauthorized(w)
	case err != nil:
		unavailable(w)
	case tokens == nil:
		unauthorized(w)
	default:
		_ = httpx.WriteProto(w, r, 200, tokens)
	}
}

func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	var q pb.RefreshTokenRequest
	if !ReadRequest(w, r, &q) {
		return
	}
	tokens, err := h.rotate(r.Context(), q.RefreshToken, q.DeviceId, false)
	respond(w, r, tokens, err)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	var q pb.LogoutRequest
	if !ReadRequest(w, r, &q) {
		return
	}
	_, err := h.rotate(r.Context(), q.RefreshToken, q.DeviceId, true)
	if err != nil {
		respond(w, r, nil, err)
		return
	}
	w.WriteHeader(204)
}

func (h *Handler) rotate(ctx context.Context, raw, device string, logout bool) (*pb.AuthTokens, error) {
	hash := pkgauth.HashToken(raw)
	var tokens *pb.AuthTokens
	err := pgx.BeginFunc(ctx, h.DB, func(tx pgx.Tx) error {
		// Serialize all descendants, including a replay racing a newer rotation.
		// Read the state in a fresh READ COMMITTED snapshot after acquiring the lock.
		var family, uid int64
		err := tx.QueryRow(ctx, "SELECT family_id FROM refresh_tokens WHERE token_hash=$1", hash).Scan(&family)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", family); err != nil {
			return err
		}
		var bound string
		var revoked, expired bool
		err = tx.QueryRow(ctx, `SELECT user_id,device_id,revoked_at IS NOT NULL,expires_at<=clock_timestamp()
 FROM refresh_tokens WHERE token_hash=$1 FOR UPDATE`, hash).Scan(&uid, &bound, &revoked, &expired)
		if err != nil {
			return err
		}
		if revoked || logout {
			_, err = tx.Exec(ctx, "UPDATE refresh_tokens SET revoked_at=now() WHERE family_id=$1", family)
			return err // Commit revocation. A refresh with no result gets 401.
		}
		if expired || bound != device {
			return invalid
		}
		if _, err = tx.Exec(ctx, "UPDATE refresh_tokens SET revoked_at=now() WHERE token_hash=$1", hash); err != nil {
			return err
		}
		tokens, err = h.issue(ctx, tx, uid, family, bound)
		return err
	})
	return tokens, err
}
