package users

import (
	"errors"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/auth"
)

type Handler struct{ DB *pgxpool.Pool }

var handle = regexp.MustCompile("^[a-z0-9_]{3,24}$")
var objectKey = regexp.MustCompile("^[a-zA-Z0-9_./-]{1,512}$")

func validProfile(q *pb.UpdateProfileRequest, userID int64) bool {
	if q.Handle == nil && q.DisplayName == nil && q.AvatarKey == nil {
		return false
	}
	if q.Handle != nil && !handle.MatchString(*q.Handle) {
		return false
	}
	if q.DisplayName != nil {
		name := *q.DisplayName
		if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 40 || strings.ContainsFunc(name, unicode.IsControl) {
			return false
		}
	}
	key := q.GetAvatarKey()
	if key == "" {
		return true
	}
	owner := strconv.FormatInt(userID, 10) + "/"
	return fs.ValidPath(key) && objectKey.MatchString(key) &&
		(strings.HasPrefix(key, "avatar/"+owner) ||
			strings.HasPrefix(key, "avatars/"+owner) ||
			strings.HasPrefix(key, "media/"+owner))
}

func (h Handler) Update(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, 401, "unauthorized", "login required")
		return
	}
	var q pb.UpdateProfileRequest
	if !auth.ReadRequest(w, r, &q) {
		return
	}
	if !validProfile(&q, claims.UserID) {
		httpx.WriteError(w, 400, httpx.CodeBadRequest, "invalid profile")
		return
	}
	u, err := auth.ScanProfile(h.DB.QueryRow(r.Context(), `UPDATE users SET handle=coalesce($2,handle),
 display_name=coalesce($3,display_name),avatar_key=nullif(coalesce($4,avatar_key),'')
 WHERE id=$1 RETURNING `+auth.ProfileColumns, claims.UserID, q.Handle, q.DisplayName, q.AvatarKey))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		httpx.WriteError(w, 409, "handle_taken", "handle unavailable")
		return
	}
	if err != nil {
		httpx.WriteError(w, 500, httpx.CodeInternal, "profile update failed")
		return
	}
	_ = httpx.WriteProto(w, r, 200, u)
}

func (h Handler) PushToken(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, 401, "unauthorized", "login required")
		return
	}
	var q pb.RegisterDeviceRequest
	if !auth.ReadRequest(w, r, &q) {
		return
	}
	if q.DeviceId != claims.DeviceID || strings.TrimSpace(q.PushToken) == "" || len(q.PushToken) > 4096 || strings.ContainsFunc(q.PushToken, unicode.IsControl) ||
		(q.Platform != pb.DevicePlatform_DEVICE_PLATFORM_ANDROID_FCM && q.Platform != pb.DevicePlatform_DEVICE_PLATFORM_IOS_APNS) {
		httpx.WriteError(w, 400, httpx.CodeBadRequest, "invalid device")
		return
	}
	_, err := h.DB.Exec(r.Context(), `INSERT INTO device_tokens(user_id,device_id,platform,push_token)
 VALUES($1,$2,$3,$4) ON CONFLICT(user_id,device_id) DO UPDATE SET
 platform=excluded.platform,push_token=excluded.push_token,updated_at=now()`, claims.UserID, q.DeviceId, int16(q.Platform), q.PushToken)
	if err != nil {
		httpx.WriteError(w, 500, httpx.CodeInternal, "registration failed")
		return
	}
	w.WriteHeader(204)
}
