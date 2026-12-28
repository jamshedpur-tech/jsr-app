package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"math/big"
)

const (
	// OpaqueTokenBytes is the number of random bytes in a refresh token.
	OpaqueTokenBytes = 32
	// DefaultOTPDigits is the length of email OTP codes.
	DefaultOTPDigits = 6

	minOTPDigits = 4
	maxOTPDigits = 10
)

// GenerateOpaqueToken returns a refresh token made of 32 crypto/rand bytes,
// base64url-encoded without padding, and its SHA-256 hash. Only the hash
// should be stored server side; raw is sent to the client once.
func GenerateOpaqueToken() (raw string, sha256Hash []byte, err error) {
	b := make([]byte, OpaqueTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("auth: generate opaque token: %w", err)
	}
	raw = base64.RawURLEncoding.EncodeToString(b)
	return raw, HashToken(raw), nil
}

// HashToken returns the SHA-256 digest of raw, used to look up stored
// refresh tokens and OTPs.
func HashToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// GenerateNumericOTP returns a uniformly random numeric code of the given
// length (DefaultOTPDigits when digits is 0) and its SHA-256 hash. digits
// must be between 4 and 10.
//
// A short numeric code has little entropy, so its hash can be brute-forced
// offline. Callers must pair it with a short expiry and an attempt limit.
func GenerateNumericOTP(digits int) (string, []byte, error) {
	if digits == 0 {
		digits = DefaultOTPDigits
	}
	if digits < minOTPDigits || digits > maxOTPDigits {
		return "", nil, fmt.Errorf("auth: otp digits must be between %d and %d, got %d",
			minOTPDigits, maxOTPDigits, digits)
	}

	code := make([]byte, digits)
	ten := big.NewInt(10)
	for i := range code {
		n, err := rand.Int(rand.Reader, ten)
		if err != nil {
			return "", nil, fmt.Errorf("auth: generate otp: %w", err)
		}
		code[i] = byte('0' + n.Int64())
	}
	s := string(code)
	return s, HashToken(s), nil
}

// VerifyOTP reports whether code hashes to hash, using a constant-time
// comparison.
func VerifyOTP(code string, hash []byte) bool {
	if code == "" || len(hash) != sha256.Size {
		return false
	}
	return subtle.ConstantTimeCompare(HashToken(code), hash) == 1
}
