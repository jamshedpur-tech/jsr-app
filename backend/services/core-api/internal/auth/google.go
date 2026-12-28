package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type GoogleIdentity struct{ Subject, Email, Name string }
type GoogleVerifier interface {
	Verify(context.Context, string) (GoogleIdentity, error)
}

var invalid = errors.New("invalid credentials")
var providerClient = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (h *Handler) googleIdentity(ctx context.Context, token string) (GoogleIdentity, error) {
	if strings.HasPrefix(token, "dev:") {
		parts := strings.SplitN(token, ":", 3)
		if h.Config.AppEnv != "dev" || len(parts) != 3 || strings.TrimSpace(parts[2]) == "" {
			return GoogleIdentity{}, invalid
		}
		email := normalizeEmail(parts[1])
		if email == "" {
			return GoogleIdentity{}, invalid
		}
		return GoogleIdentity{"dev:" + email, email, parts[2]}, nil
	}
	if h.Google == nil {
		return GoogleIdentity{}, invalid
	}
	return h.Google.Verify(ctx, token)
}

type Google struct {
	ClientID string
	mu       sync.Mutex
	keys     map[string]*rsa.PublicKey
	until    time.Time
}

// Only accept keys from Google's fixed endpoint. Cache the whole set so
// random key IDs cannot force a network request on every failed login.
func (g *Google) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Now().Before(g.until) {
		return g.keys[kid], nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://www.googleapis.com/oauth2/v1/certs", nil)
	if err != nil {
		return nil, err
	}
	resp, err := providerClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("google keys unavailable")
	}
	var certs map[string]string
	if err = json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&certs); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey)
	for id, s := range certs {
		block, _ := pem.Decode([]byte(s))
		if block == nil {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		if key, ok := cert.PublicKey.(*rsa.PublicKey); ok {
			keys[id] = key
		}
	}
	ttl := 300
	for directive := range strings.SplitSeq(resp.Header.Get("Cache-Control"), ",") {
		if s, ok := strings.CutPrefix(strings.TrimSpace(directive), "max-age="); ok {
			if n, e := strconv.Atoi(s); e == nil {
				ttl = min(ttl, max(n, 0))
			}
		}
	}
	g.keys = keys
	g.until = time.Now().Add(time.Duration(ttl) * time.Second)
	return keys[kid], nil
}

func (g *Google) Verify(ctx context.Context, token string) (GoogleIdentity, error) {
	var zero GoogleIdentity
	parts := strings.Split(token, ".")
	if g.ClientID == "" || len(parts) != 3 {
		return zero, invalid
	}
	decode := base64.RawURLEncoding.DecodeString
	var header struct{ Alg, Kid string }
	head, err := decode(parts[0])
	if err != nil || json.Unmarshal(head, &header) != nil || header.Alg != "RS256" || header.Kid == "" {
		return zero, invalid
	}
	sig, err := decode(parts[2])
	if err != nil {
		return zero, invalid
	}
	key, err := g.key(ctx, header.Kid)
	if err != nil {
		return zero, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if key == nil || rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) != nil {
		return zero, invalid
	}
	var c struct {
		Iss, Aud, Sub, Email, Name, Hd string
		Exp, Iat, Nbf                  int64
		Verified                       bool `json:"email_verified"`
	}
	payload, err := decode(parts[1])
	now := time.Now().Unix()
	if err != nil || json.Unmarshal(payload, &c) != nil || c.Aud != g.ClientID ||
		(c.Iss != "accounts.google.com" && c.Iss != "https://accounts.google.com") ||
		c.Sub == "" || c.Exp <= now || c.Iat <= 0 || c.Iat > now+60 || c.Nbf > now || !c.Verified {
		return zero, invalid
	}
	// Linking by email requires Google to be authoritative for that mailbox.
	if c.Hd == "" && !strings.HasSuffix(strings.ToLower(c.Email), "@gmail.com") {
		return zero, invalid
	}
	return GoogleIdentity{c.Sub, c.Email, c.Name}, nil
}
