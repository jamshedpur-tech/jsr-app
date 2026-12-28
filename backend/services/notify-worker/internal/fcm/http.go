package fcm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// DefaultEndpoint is the FCM HTTP v1 API origin.
const DefaultEndpoint = "https://fcm.googleapis.com"

// Option configures an HTTPSender.
type Option func(*HTTPSender)

// WithHTTPClient sets the HTTP client used for token exchange and sends.
func WithHTTPClient(c *http.Client) Option {
	return func(s *HTTPSender) { s.client = c }
}

// WithEndpoint overrides the FCM API origin (tests).
func WithEndpoint(origin string) Option {
	return func(s *HTTPSender) { s.endpoint = origin }
}

// WithClock overrides time.Now (tests).
func WithClock(now func() time.Time) Option {
	return func(s *HTTPSender) { s.now = now }
}

// HTTPSender sends data-only messages through the FCM HTTP v1 API.
type HTTPSender struct {
	client   *http.Client
	endpoint string
	now      func() time.Time
	sendURL  string
	tokens   *tokenSource
}

// NewHTTPSender builds a sender from a service-account key JSON document.
// projectID defaults to the key's project_id when empty.
func NewHTTPSender(credentialsJSON []byte, projectID string, opts ...Option) (*HTTPSender, error) {
	sa, key, err := parseServiceAccount(credentialsJSON)
	if err != nil {
		return nil, err
	}
	if projectID == "" {
		projectID = sa.ProjectID
	}
	if projectID == "" {
		return nil, errors.New("fcm: project ID missing (set FCM_PROJECT_ID)")
	}
	s := &HTTPSender{
		client:   &http.Client{Timeout: 10 * time.Second},
		endpoint: DefaultEndpoint,
		now:      time.Now,
	}
	for _, o := range opts {
		o(s)
	}
	s.sendURL = s.endpoint + "/v1/projects/" + url.PathEscape(projectID) + "/messages:send"
	s.tokens = &tokenSource{
		email:    sa.ClientEmail,
		keyID:    sa.PrivateKeyID,
		key:      key,
		tokenURL: sa.TokenURI,
		client:   s.client,
		now:      s.now,
	}
	return s, nil
}

type androidConfig struct {
	Priority    string `json:"priority"`
	CollapseKey string `json:"collapse_key,omitempty"`
	TTL         string `json:"ttl"`
}

type v1Message struct {
	Token   string            `json:"token"`
	Data    map[string]string `json:"data"`
	Android androidConfig     `json:"android"`
}

type v1Request struct {
	Message v1Message `json:"message"`
}

// Send implements Sender. A 401 refreshes the access token and retries once.
func (s *HTTPSender) Send(ctx context.Context, m Message) error {
	ttl := m.TTL
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	body, err := json.Marshal(v1Request{Message: v1Message{
		Token: m.Token,
		Data:  m.Data,
		Android: androidConfig{
			Priority:    "HIGH",
			CollapseKey: m.CollapseKey,
			TTL:         strconv.FormatInt(int64(ttl/time.Second), 10) + "s",
		},
	}})
	if err != nil {
		return fmt.Errorf("fcm: marshal: %w", err)
	}
	for attempt := 0; ; attempt++ {
		tok, err := s.tokens.Token(ctx)
		if err != nil {
			return err
		}
		err = s.post(ctx, tok, body)
		var fe *Error
		if attempt == 0 && errors.As(err, &fe) && fe.HTTPStatus == http.StatusUnauthorized {
			s.tokens.invalidate(tok)
			continue
		}
		return err
	}
}

func (s *HTTPSender) post(ctx context.Context, accessToken string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.sendURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("fcm: request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("fcm: send: %w: %w", ErrRetryable, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	return parseError(resp.StatusCode, raw)
}

// parseError decodes a google.rpc.Status error body, including the
// FcmError detail that carries errorCode (UNREGISTERED, QUOTA_EXCEEDED, ...).
func parseError(status int, raw []byte) *Error {
	var env struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
			Details []struct {
				Type      string `json:"@type"`
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &env)
	e := &Error{
		HTTPStatus: status,
		Status:     env.Error.Status,
		Message:    env.Error.Message,
		Retryable:  retryableStatus(status),
	}
	for _, d := range env.Error.Details {
		if d.Type == "type.googleapis.com/google.firebase.fcm.v1.FcmError" && d.ErrorCode != "" {
			e.ErrorCode = d.ErrorCode
		}
	}
	return e
}
