package reports

import (
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/snowflake"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/auth"
)

// insertReportSQL fills target_user_id from a reported map pin's author when
// the client left it empty. The LEFT JOIN files the report even when the pin
// does not exist, so the endpoint cannot be used to probe for pins.
const insertReportSQL = `INSERT INTO reports(id,reporter_id,target_user_id,channel_id,message_id,map_pin_id,reason,notes)
SELECT $1, $2, COALESCE(nullif($3::bigint,0), p.author_id), nullif($4::bigint,0), nullif($5::bigint,0),
       nullif($8::bigint,0), $6, $7
FROM (SELECT 1) one LEFT JOIN map_pins p ON p.id = nullif($8::bigint,0)`

type Handler struct {
	DB  *pgxpool.Pool
	IDs *snowflake.Generator
}

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, 401, "unauthorized", "login required")
		return
	}
	var q pb.CreateReportRequest
	if !auth.ReadRequest(w, r, &q) {
		return
	}
	if q.Reason < pb.ReportReason_REPORT_REASON_SPAM || q.Reason > pb.ReportReason_REPORT_REASON_OTHER ||
		q.TargetUserId < 0 || q.ChannelId < 0 || q.MessageId < 0 || q.MapPinId < 0 ||
		(q.TargetUserId == 0 && q.ChannelId == 0 && q.MessageId == 0 && q.MapPinId == 0) || strings.ContainsRune(q.Notes, 0) {
		httpx.WriteError(w, 400, httpx.CodeBadRequest, "invalid report")
		return
	}
	id, err := h.IDs.Next()
	if err == nil {
		_, err = h.DB.Exec(r.Context(), insertReportSQL, id, claims.UserID, q.TargetUserId, q.ChannelId, q.MessageId, int16(q.Reason), q.Notes, q.MapPinId)
	}
	if err != nil {
		httpx.WriteError(w, 500, httpx.CodeInternal, "report failed")
		return
	}
	_ = httpx.WriteProto(w, r, 201, &pb.ReportResponse{ReportId: id})
}
