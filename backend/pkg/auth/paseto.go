// Package auth provides PASETO v4.public access tokens plus opaque refresh
// token and email OTP helpers for jamshedpur.tech services.
//
// Only core-api holds the Ed25519 private key and uses Signer. Every other
// service (gateway-ws, media-worker, notify-worker) only needs the public key
// and uses Verifier.
package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"aidanwoods.dev/go-paseto"
)

const (
	// Issuer is the required "iss" claim of every access token.
	Issuer = "jamshedpur.tech"
	// Audience is the required "aud" claim of every access token.
	Audience = "jsr-client"
	// DefaultAccessTokenTTL is used when SignAccessToken receives ttl <= 0.
	DefaultAccessTokenTTL = 15 * time.Minute

	claimHandle   = "handle"
	claimDeviceID = "did"
)

var (
	// ErrInvalidToken is returned (possibly wrapped) for every token that
	// fails verification: bad encoding, bad signature, wrong issuer or
	// audience, missing claims, expired, or not yet valid.
	ErrInvalidToken = errors.New("auth: invalid access token")
	// ErrTokenExpired is additionally wrapped when the only problem is that
	// the token's "exp" has passed, so clients can be told to refresh.
	ErrTokenExpired = errors.New("auth: access token expired")
	// ErrTokenNotYetValid is additionally wrapped when "nbf" is in the future.
	ErrTokenNotYetValid = errors.New("auth: access token not yet valid")
	// ErrInvalidKey is returned when key material cannot be used.
	ErrInvalidKey = errors.New("auth: invalid ed25519 key")
	// ErrInvalidClaims is returned when Claims cannot be signed.
	ErrInvalidClaims = errors.New("auth: invalid claims")
)

// Claims are the identity claims carried by an access token.
//
// UserID is serialised as a decimal string in "sub" so 64-bit snowflake IDs
// survive JSON number handling without precision loss. Times have second
// precision (RFC 3339), matching the PASETO registered claims.
type Claims struct {
	UserID    int64
	Handle    string
	DeviceID  string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// GenerateKeyPair creates a new Ed25519 key pair using crypto/rand.
func GenerateKeyPair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("auth: generate ed25519 key: %w", err)
	}
	return pub, priv, nil
}

// Signer issues v4.public access tokens. It is safe for concurrent use.
type Signer struct {
	key paseto.V4AsymmetricSecretKey
	pub ed25519.PublicKey
	now func() time.Time
}

// NewSigner wraps a 64-byte Ed25519 private key.
func NewSigner(privateKey ed25519.PrivateKey) (*Signer, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: private key must be %d bytes, got %d",
			ErrInvalidKey, ed25519.PrivateKeySize, len(privateKey))
	}
	key, err := paseto.NewV4AsymmetricSecretKeyFromEd25519(privateKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	return &Signer{
		key: key,
		pub: ed25519.PublicKey(key.Public().ExportBytes()),
		now: time.Now,
	}, nil
}

// NewSignerFromHex accepts either a hex-encoded 64-byte Ed25519 private key
// (seed || public key) or a hex-encoded 32-byte seed.
func NewSignerFromHex(hexKey string) (*Signer, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(hexKey))
	if err != nil {
		return nil, fmt.Errorf("%w: private key is not valid hex", ErrInvalidKey)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return NewSigner(ed25519.NewKeyFromSeed(raw))
	case ed25519.PrivateKeySize:
		return NewSigner(ed25519.PrivateKey(raw))
	default:
		return nil, fmt.Errorf("%w: private key must be %d or %d bytes, got %d",
			ErrInvalidKey, ed25519.SeedSize, ed25519.PrivateKeySize, len(raw))
	}
}

// PublicKey returns the Ed25519 public key matching the signer's private key.
func (s *Signer) PublicKey() ed25519.PublicKey {
	return append(ed25519.PublicKey(nil), s.pub...)
}

// SignAccessToken issues a v4.public token for claims. claims.IssuedAt and
// claims.ExpiresAt are ignored and set from the current time and ttl
// (DefaultAccessTokenTTL when ttl <= 0). It returns the token and its expiry.
func (s *Signer) SignAccessToken(claims Claims, ttl time.Duration) (string, time.Time, error) {
	if claims.UserID <= 0 {
		return "", time.Time{}, fmt.Errorf("%w: user id must be positive", ErrInvalidClaims)
	}
	if claims.DeviceID == "" {
		return "", time.Time{}, fmt.Errorf("%w: device id is required", ErrInvalidClaims)
	}
	if ttl <= 0 {
		ttl = DefaultAccessTokenTTL
	}

	// PASETO times are RFC 3339 with second precision; truncate so the
	// returned expiry matches the encoded "exp" exactly.
	now := s.now().UTC().Truncate(time.Second)
	exp := now.Add(ttl).Truncate(time.Second)

	t := paseto.NewToken()
	t.SetIssuer(Issuer)
	t.SetAudience(Audience)
	t.SetSubject(strconv.FormatInt(claims.UserID, 10))
	t.SetIssuedAt(now)
	t.SetNotBefore(now)
	t.SetExpiration(exp)
	t.SetString(claimHandle, claims.Handle)
	t.SetString(claimDeviceID, claims.DeviceID)

	return t.V4Sign(s.key, nil), exp, nil
}

// Verifier validates v4.public access tokens. It is safe for concurrent use.
type Verifier struct {
	key paseto.V4AsymmetricPublicKey
	now func() time.Time
}

// NewVerifier wraps a 32-byte Ed25519 public key.
func NewVerifier(publicKey ed25519.PublicKey) (*Verifier, error) {
	if len(publicKey) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: public key must be %d bytes, got %d",
			ErrInvalidKey, ed25519.PublicKeySize, len(publicKey))
	}
	key, err := paseto.NewV4AsymmetricPublicKeyFromEd25519(publicKey)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	return &Verifier{key: key, now: time.Now}, nil
}

// NewVerifierFromHex accepts a hex-encoded 32-byte Ed25519 public key.
func NewVerifierFromHex(hexKey string) (*Verifier, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(hexKey))
	if err != nil {
		return nil, fmt.Errorf("%w: public key is not valid hex", ErrInvalidKey)
	}
	return NewVerifier(ed25519.PublicKey(raw))
}

// VerifyAccessToken checks the Ed25519 signature, issuer, audience, expiry
// and not-before of token and returns its claims. Every failure wraps
// ErrInvalidToken; expiry and not-before failures also wrap ErrTokenExpired
// and ErrTokenNotYetValid respectively.
func (v *Verifier) VerifyAccessToken(token string) (Claims, error) {
	now := v.now()
	parser := paseto.MakeParser([]paseto.Rule{
		paseto.IssuedBy(Issuer),
		paseto.ForAudience(Audience),
		notExpiredAt(now),
		notBeforeAt(now),
	})

	t, err := parser.ParseV4Public(v.key, token, nil)
	if err != nil {
		return Claims{}, invalid(err)
	}

	sub, err := t.GetSubject()
	if err != nil {
		return Claims{}, invalid(err)
	}
	userID, err := strconv.ParseInt(sub, 10, 64)
	if err != nil || userID <= 0 {
		return Claims{}, invalid(fmt.Errorf("malformed subject %q", sub))
	}
	handle, err := t.GetString(claimHandle)
	if err != nil {
		return Claims{}, invalid(err)
	}
	deviceID, err := t.GetString(claimDeviceID)
	if err != nil || deviceID == "" {
		return Claims{}, invalid(errors.New("missing device id"))
	}
	iat, err := t.GetIssuedAt()
	if err != nil {
		return Claims{}, invalid(err)
	}
	exp, err := t.GetExpiration()
	if err != nil {
		return Claims{}, invalid(err)
	}

	return Claims{
		UserID:    userID,
		Handle:    handle,
		DeviceID:  deviceID,
		IssuedAt:  iat,
		ExpiresAt: exp,
	}, nil
}

func invalid(err error) error {
	return fmt.Errorf("%w: %w", ErrInvalidToken, err)
}

// notExpiredAt requires an "exp" claim that is not before now. It replaces
// paseto.NotExpired so the clock can be controlled in tests.
func notExpiredAt(now time.Time) paseto.Rule {
	return func(t paseto.Token) error {
		exp, err := t.GetExpiration()
		if err != nil {
			return err
		}
		if now.After(exp) {
			return ErrTokenExpired
		}
		return nil
	}
}

// notBeforeAt requires an "nbf" claim that is not after now.
func notBeforeAt(now time.Time) paseto.Rule {
	return func(t paseto.Token) error {
		nbf, err := t.GetNotBefore()
		if err != nil {
			return err
		}
		if now.Before(nbf) {
			return ErrTokenNotYetValid
		}
		return nil
	}
}
