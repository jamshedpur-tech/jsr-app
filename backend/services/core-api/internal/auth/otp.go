package auth

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
)

const maxOTPAttempts = 5

func (h *Handler) requestOTP(w http.ResponseWriter, r *http.Request) {
	var q pb.OtpRequest
	if !ReadRequest(w, r, &q) {
		return
	}
	email := normalizeEmail(q.Email)
	if email == "" {
		badRequest(w)
		return
	}
	ctx := r.Context()
	key := hex.EncodeToString(pkgauth.HashToken(email))
	decision, err := h.OTPRate.Allow(ctx, key)
	if err == nil && decision.Allowed {
		daily, initErr := h.mailboxLimiter()
		if initErr != nil {
			unavailable(w)
			return
		}
		decision, err = daily.Allow(ctx, key)
	}
	if err != nil {
		unavailable(w)
		return
	}
	if !decision.Allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(decision.RetryAfter.Seconds())))))
		httpx.WriteError(w, 429, httpx.CodeRateLimited, "try again later")
		return
	}
	if h.Config.AppEnv != "dev" && h.Config.ResendAPIKey == "" {
		unavailable(w)
		return
	}
	code, hash, err := pkgauth.GenerateNumericOTP(6)
	if err != nil {
		unavailable(w)
		return
	}
	tag, err := h.DB.Exec(ctx, `INSERT INTO email_otps(email,code_hash,expires_at,attempts)
 VALUES($1,$2,now()+interval '10 minutes',0)
 ON CONFLICT(email) DO UPDATE SET code_hash=excluded.code_hash,expires_at=excluded.expires_at,
 attempts=CASE WHEN email_otps.expires_at > now() THEN email_otps.attempts ELSE 0 END,
 created_at=now()
 WHERE email_otps.attempts < $3 OR email_otps.expires_at <= now()`, email, hash, maxOTPAttempts)
	if err != nil {
		unavailable(w)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, 429, httpx.CodeRateLimited, "try again later")
		return
	}
	result, err := h.deliver(ctx, email, code)
	if err != nil {
		// Invalidate the undelivered code without erasing prior failures.
		_, _ = h.DB.Exec(ctx, "UPDATE email_otps SET code_hash='' WHERE email=$1 AND code_hash=$2", email, hash)
		unavailable(w)
		return
	}
	_ = httpx.WriteProto(w, r, 200, result)
}

func (h *Handler) deliver(ctx context.Context, email, code string) (*pb.OtpRequestResponse, error) {
	result := &pb.OtpRequestResponse{RetryAfterSec: 60}
	if h.Config.ResendAPIKey == "" {
		if h.Config.AppEnv != "dev" {
			return result, errors.New("email delivery not configured")
		}
		slog.Info("development OTP", "code", code)
		result.DevOtpHint = &code
		return result, nil
	}
	body, err := json.Marshal(map[string]any{"from": h.Config.EmailFrom, "to": []string{email}, "subject": "Jamshedpur Tech sign-in code", "text": "Your code is " + code + ". It expires in 10 minutes."})
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.resend.com/emails", bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	req.Header.Set("Authorization", "Bearer "+h.Config.ResendAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := providerClient.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return result, errors.New("email delivery failed")
	}
	return result, nil
}

func (h *Handler) verifyOTP(w http.ResponseWriter, r *http.Request) {
	var q pb.OtpVerifyRequest
	if !ReadRequest(w, r, &q) {
		return
	}
	email := normalizeEmail(q.Email)
	if email == "" || !validDevice(q.DeviceId) {
		badRequest(w)
		return
	}
	h.login(w, r, 2, email, email, "", q.DeviceId, q.Otp)
}

func consumeOTP(ctx context.Context, tx pgx.Tx, email, code string) (bool, error) {
	var hash []byte
	var attempts int
	var expired bool
	err := tx.QueryRow(ctx, `SELECT code_hash,attempts,expires_at<=clock_timestamp()
 FROM email_otps WHERE email=$1 FOR UPDATE`, email).Scan(&hash, &attempts, &expired)
	if err != nil || expired || attempts >= maxOTPAttempts {
		return false, err
	}
	if !pkgauth.VerifyOTP(code, hash) {
		_, err = tx.Exec(ctx, "UPDATE email_otps SET attempts=attempts+1 WHERE email=$1", email)
		return false, err
	}
	_, err = tx.Exec(ctx, "DELETE FROM email_otps WHERE email=$1", email)
	return err == nil, err
}
