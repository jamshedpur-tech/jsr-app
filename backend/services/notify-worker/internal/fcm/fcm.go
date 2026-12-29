// Package fcm sends data-only pushes through Firebase Cloud Messaging HTTP
// v1 using only the standard library (service-account JWT signed with
// crypto/rsa, OAuth2 token exchange over net/http). When no Firebase
// credentials are configured, DevLogSender logs pushes as structured JSON so
// local, CI and emulator stacks need no Firebase project.
package fcm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
)

// Sentinel errors. Test with errors.Is.
var (
	// ErrUnregistered means FCM reported the token as no longer valid
	// (errorCode UNREGISTERED). The token must be deleted.
	ErrUnregistered = errors.New("fcm: token unregistered")
	// ErrRetryable marks transient failures (network, 429, 5xx) worth a
	// redelivery.
	ErrRetryable = errors.New("fcm: retryable")
)

// DefaultTTL is how long FCM keeps an undelivered push.
const DefaultTTL = 24 * time.Hour

// Message is one data-only push to one device token.
type Message struct {
	Token       string
	Data        map[string]string
	CollapseKey string
	TTL         time.Duration // 0 means DefaultTTL
}

// Sender delivers one Message.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// Error is a non-2xx FCM or OAuth2 response.
type Error struct {
	HTTPStatus int
	Status     string // google.rpc status, e.g. NOT_FOUND
	ErrorCode  string // FcmError.errorCode, e.g. UNREGISTERED
	Message    string
	Retryable  bool
}

func (e *Error) Error() string {
	code := e.ErrorCode
	if code == "" {
		code = e.Status
	}
	return fmt.Sprintf("fcm: http %d %s: %s", e.HTTPStatus, code, e.Message)
}

// Is matches ErrUnregistered and ErrRetryable.
func (e *Error) Is(target error) bool {
	switch target {
	case ErrUnregistered:
		return e.ErrorCode == "UNREGISTERED"
	case ErrRetryable:
		return e.Retryable
	}
	return false
}

// DevLogSender logs every push instead of sending it.
type DevLogSender struct {
	Log *slog.Logger
}

// Send implements Sender.
func (d *DevLogSender) Send(ctx context.Context, m Message) error {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	log.InfoContext(ctx, "push (dev log sender, FCM disabled)",
		"adapter", "devlog",
		"token", RedactToken(m.Token),
		"collapse_key", m.CollapseKey,
		slog.Any("data", m.Data),
	)
	return nil
}

// RedactToken keeps only the last 6 characters of a device token for logs.
func RedactToken(tok string) string {
	const keep = 6
	if len(tok) <= keep {
		return strings.Repeat("*", len(tok))
	}
	return "..." + tok[len(tok)-keep:]
}

// Env variable names read by NewFromEnv.
const (
	EnvCredentials = "FCM_CREDENTIALS_JSON"
	EnvProjectID   = "FCM_PROJECT_ID"
)

// NewFromEnv returns an HTTPSender when FCM_CREDENTIALS_JSON and
// FCM_PROJECT_ID are set, and a DevLogSender otherwise. If only
// FCM_CREDENTIALS_JSON is set, the project ID is taken from the service
// account's project_id. FCM_CREDENTIALS_JSON holds either the JSON document
// itself or a path to it. The returned bool reports whether real FCM is used.
func NewFromEnv(getenv func(string) string, log *slog.Logger, opts ...Option) (Sender, bool, error) {
	creds := strings.TrimSpace(getenv(EnvCredentials))
	project := strings.TrimSpace(getenv(EnvProjectID))
	if creds == "" {
		if project != "" {
			log.Warn("FCM_PROJECT_ID set without FCM_CREDENTIALS_JSON; using dev log sender")
		}
		return &DevLogSender{Log: log}, false, nil
	}
	raw := []byte(creds)
	if !strings.HasPrefix(creds, "{") {
		b, err := os.ReadFile(creds)
		if err != nil {
			return nil, false, fmt.Errorf("fcm: read %s: %w", EnvCredentials, err)
		}
		raw = b
	}
	s, err := NewHTTPSender(raw, project, opts...)
	if err != nil {
		return nil, false, err
	}
	return s, true, nil
}
