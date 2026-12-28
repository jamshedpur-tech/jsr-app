package auth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/bits"
	"strings"
	"sync"
	"testing"
	"time"

	"aidanwoods.dev/go-paseto"
)

const v4PublicHeader = "v4.public."

func newTestPair(t *testing.T) (*Signer, *Verifier) {
	t.Helper()
	pub, priv, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	s, err := NewSigner(priv)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	v, err := NewVerifier(pub)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}
	return s, v
}

func testClaims() Claims {
	return Claims{UserID: 1234567890123456789, Handle: "tata_steel", DeviceID: "dev-abc-123"}
}

func fixedClock(t time.Time) func() time.Time { return func() time.Time { return t } }

func TestSignVerifyRoundtrip(t *testing.T) {
	s, v := newTestPair(t)
	now := time.Date(2026, 12, 28, 10, 0, 0, 500_000_000, time.UTC)
	s.now = fixedClock(now)
	v.now = fixedClock(now.Add(time.Minute))

	tok, exp, err := s.SignAccessToken(testClaims(), 10*time.Minute)
	if err != nil {
		t.Fatalf("SignAccessToken: %v", err)
	}
	if !strings.HasPrefix(tok, v4PublicHeader) {
		t.Fatalf("token %q does not have %q header", tok, v4PublicHeader)
	}
	wantIat := now.Truncate(time.Second)
	if want := wantIat.Add(10 * time.Minute); !exp.Equal(want) {
		t.Fatalf("exp = %v, want %v", exp, want)
	}

	got, err := v.VerifyAccessToken(tok)
	if err != nil {
		t.Fatalf("VerifyAccessToken: %v", err)
	}
	want := testClaims()
	if got.UserID != want.UserID || got.Handle != want.Handle || got.DeviceID != want.DeviceID {
		t.Fatalf("claims = %+v, want %+v", got, want)
	}
	if !got.IssuedAt.Equal(wantIat) {
		t.Fatalf("IssuedAt = %v, want %v", got.IssuedAt, wantIat)
	}
	if !got.ExpiresAt.Equal(exp) {
		t.Fatalf("ExpiresAt = %v, want %v", got.ExpiresAt, exp)
	}
}

func TestSignDefaultTTL(t *testing.T) {
	s, v := newTestPair(t)
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	s.now = fixedClock(now)
	v.now = fixedClock(now)

	for _, ttl := range []time.Duration{0, -time.Second} {
		tok, exp, err := s.SignAccessToken(testClaims(), ttl)
		if err != nil {
			t.Fatalf("ttl %v: SignAccessToken: %v", ttl, err)
		}
		if want := now.Add(15 * time.Minute); !exp.Equal(want) {
			t.Fatalf("ttl %v: exp = %v, want %v", ttl, exp, want)
		}
		if _, err := v.VerifyAccessToken(tok); err != nil {
			t.Fatalf("ttl %v: VerifyAccessToken: %v", ttl, err)
		}
	}
}

func TestSignRejectsInvalidClaims(t *testing.T) {
	s, _ := newTestPair(t)
	cases := map[string]Claims{
		"zero user":    {UserID: 0, DeviceID: "d"},
		"negative":     {UserID: -1, DeviceID: "d"},
		"empty device": {UserID: 1},
	}
	for name, c := range cases {
		if _, _, err := s.SignAccessToken(c, time.Minute); !errors.Is(err, ErrInvalidClaims) {
			t.Errorf("%s: err = %v, want ErrInvalidClaims", name, err)
		}
	}
}

func TestVerifyRejectsExpired(t *testing.T) {
	s, v := newTestPair(t)
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	s.now = fixedClock(now)
	tok, exp, err := s.SignAccessToken(testClaims(), DefaultAccessTokenTTL)
	if err != nil {
		t.Fatal(err)
	}

	v.now = fixedClock(exp)
	if _, err := v.VerifyAccessToken(tok); err != nil {
		t.Fatalf("token should be valid exactly at exp: %v", err)
	}

	v.now = fixedClock(exp.Add(time.Second))
	_, err = v.VerifyAccessToken(tok)
	if !errors.Is(err, ErrInvalidToken) || !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("err = %v, want ErrInvalidToken and ErrTokenExpired", err)
	}
}

func TestVerifyRejectsExpiredRealClock(t *testing.T) {
	s, v := newTestPair(t)
	s.now = func() time.Time { return time.Now().Add(-time.Hour) }
	tok, _, err := s.SignAccessToken(testClaims(), DefaultAccessTokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.VerifyAccessToken(tok); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("err = %v, want ErrTokenExpired", err)
	}
}

func TestVerifyRejectsNotYetValid(t *testing.T) {
	s, v := newTestPair(t)
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	s.now = fixedClock(now)
	tok, _, err := s.SignAccessToken(testClaims(), DefaultAccessTokenTTL)
	if err != nil {
		t.Fatal(err)
	}
	v.now = fixedClock(now.Add(-time.Second))
	_, err = v.VerifyAccessToken(tok)
	if !errors.Is(err, ErrInvalidToken) || !errors.Is(err, ErrTokenNotYetValid) {
		t.Fatalf("err = %v, want ErrInvalidToken and ErrTokenNotYetValid", err)
	}
}

func TestVerifyRejectsTamperedToken(t *testing.T) {
	s, v := newTestPair(t)
	tok, _, err := s.SignAccessToken(Claims{UserID: 42, Handle: "h", DeviceID: "d"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	body, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(tok, v4PublicHeader))
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= ed25519.SignatureSize {
		t.Fatalf("unexpected body length %d", len(body))
	}
	encode := func(b []byte) string { return v4PublicHeader + base64.RawURLEncoding.EncodeToString(b) }

	// Escalate the subject to another user while keeping the original signature.
	payload := bytes.Replace(body, []byte(`"sub":"42"`), []byte(`"sub":"43"`), 1)
	if bytes.Equal(payload, body) {
		t.Fatal("subject claim not found in payload")
	}

	sigFlipped := bytes.Clone(body)
	sigFlipped[len(sigFlipped)-1] ^= 0x01

	msgFlipped := bytes.Clone(body)
	msgFlipped[0] ^= 0x01

	cases := map[string]string{
		"subject swapped":   encode(payload),
		"signature flipped": encode(sigFlipped),
		"message flipped":   encode(msgFlipped),
		"truncated":         tok[:len(tok)-4],
		"local header":      "v4.local." + strings.TrimPrefix(tok, v4PublicHeader),
		"v2 header":         "v2.public." + strings.TrimPrefix(tok, v4PublicHeader),
		"empty":             "",
		"garbage":           "not-a-token",
	}
	for name, bad := range cases {
		if _, err := v.VerifyAccessToken(bad); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: err = %v, want ErrInvalidToken", name, err)
		}
	}
}

func TestVerifyRejectsWrongPublicKey(t *testing.T) {
	s, _ := newTestPair(t)
	_, other := newTestPair(t)
	tok, _, err := s.SignAccessToken(testClaims(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.VerifyAccessToken(tok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

// signRaw signs arbitrary claims with the signer's key so tests can build
// correctly signed tokens that violate the claim rules.
func signRaw(s *Signer, mutate func(*paseto.Token)) string {
	now := time.Now().UTC()
	tok := paseto.NewToken()
	tok.SetIssuer(Issuer)
	tok.SetAudience(Audience)
	tok.SetSubject("42")
	tok.SetIssuedAt(now)
	tok.SetNotBefore(now)
	tok.SetExpiration(now.Add(time.Minute))
	tok.SetString(claimHandle, "h")
	tok.SetString(claimDeviceID, "d")
	mutate(&tok)
	return tok.V4Sign(s.key, nil)
}

func TestVerifyRejectsBadClaims(t *testing.T) {
	s, v := newTestPair(t)

	if _, err := v.VerifyAccessToken(signRaw(s, func(*paseto.Token) {})); err != nil {
		t.Fatalf("control token rejected: %v", err)
	}

	cases := map[string]func(*paseto.Token){
		"wrong issuer":    func(t *paseto.Token) { t.SetIssuer("evil.example") },
		"wrong audience":  func(t *paseto.Token) { t.SetAudience("jsr-admin") },
		"missing issuer":  func(t *paseto.Token) { t.Set("iss", nil) },
		"non-numeric sub": func(t *paseto.Token) { t.SetSubject("abc") },
		"zero sub":        func(t *paseto.Token) { t.SetSubject("0") },
		"empty device":    func(t *paseto.Token) { t.SetString(claimDeviceID, "") },
		"numeric handle":  func(t *paseto.Token) { _ = t.Set(claimHandle, 7) },
		"bad exp":         func(t *paseto.Token) { t.SetString("exp", "tomorrow") },
	}
	for name, mutate := range cases {
		if _, err := v.VerifyAccessToken(signRaw(s, mutate)); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: err = %v, want ErrInvalidToken", name, err)
		}
	}

	// Claims missing entirely, built from JSON so the key is truly absent.
	for _, missing := range []string{"exp", "nbf", "sub", claimDeviceID, claimHandle, "iat"} {
		claims := map[string]any{
			"iss": Issuer, "aud": Audience, "sub": "42",
			"iat":       time.Now().UTC().Format(time.RFC3339),
			"nbf":       time.Now().UTC().Format(time.RFC3339),
			"exp":       time.Now().Add(time.Minute).UTC().Format(time.RFC3339),
			claimHandle: "h", claimDeviceID: "d",
		}
		delete(claims, missing)
		tok, err := paseto.MakeToken(claims, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := v.VerifyAccessToken(tok.V4Sign(s.key, nil)); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("missing %s: err = %v, want ErrInvalidToken", missing, err)
		}
	}
}

func TestVerifyRejectsImplicitAssertionMismatch(t *testing.T) {
	s, v := newTestPair(t)
	now := time.Now().UTC()
	tok := paseto.NewToken()
	tok.SetIssuer(Issuer)
	tok.SetAudience(Audience)
	tok.SetSubject("42")
	tok.SetIssuedAt(now)
	tok.SetNotBefore(now)
	tok.SetExpiration(now.Add(time.Minute))
	tok.SetString(claimDeviceID, "d")
	tok.SetString(claimHandle, "h")
	if _, err := v.VerifyAccessToken(tok.V4Sign(s.key, []byte("other-context"))); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func TestHexConstructors(t *testing.T) {
	pub, priv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	fromPriv, err := NewSignerFromHex(hex.EncodeToString(priv))
	if err != nil {
		t.Fatalf("NewSignerFromHex(private): %v", err)
	}
	fromSeed, err := NewSignerFromHex("  " + hex.EncodeToString(priv.Seed()) + "\n")
	if err != nil {
		t.Fatalf("NewSignerFromHex(seed): %v", err)
	}
	if !fromPriv.PublicKey().Equal(pub) || !fromSeed.PublicKey().Equal(pub) {
		t.Fatal("signer public key does not match generated key")
	}
	v, err := NewVerifierFromHex(hex.EncodeToString(pub))
	if err != nil {
		t.Fatalf("NewVerifierFromHex: %v", err)
	}
	for _, s := range []*Signer{fromPriv, fromSeed} {
		tok, _, err := s.SignAccessToken(testClaims(), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := v.VerifyAccessToken(tok); err != nil {
			t.Fatalf("VerifyAccessToken: %v", err)
		}
	}

	// PublicKey must return a copy.
	k := fromPriv.PublicKey()
	k[0] ^= 0xff
	if !fromPriv.PublicKey().Equal(pub) {
		t.Fatal("PublicKey exposes internal state")
	}
}

func TestInvalidKeys(t *testing.T) {
	pub, priv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	// Private key whose embedded public half does not match its seed.
	mismatched := bytes.Clone(priv)
	mismatched[63] ^= 0xff

	signerCases := map[string]func() (*Signer, error){
		"nil":           func() (*Signer, error) { return NewSigner(nil) },
		"short":         func() (*Signer, error) { return NewSigner(priv[:63]) },
		"mismatched":    func() (*Signer, error) { return NewSigner(mismatched) },
		"hex garbage":   func() (*Signer, error) { return NewSignerFromHex("zz") },
		"hex wrong len": func() (*Signer, error) { return NewSignerFromHex(hex.EncodeToString(priv[:40])) },
		"hex empty":     func() (*Signer, error) { return NewSignerFromHex("") },
	}
	for name, fn := range signerCases {
		if s, err := fn(); !errors.Is(err, ErrInvalidKey) || s != nil {
			t.Errorf("signer %s: (%v, %v), want (nil, ErrInvalidKey)", name, s, err)
		}
	}

	verifierCases := map[string]func() (*Verifier, error){
		"nil":           func() (*Verifier, error) { return NewVerifier(nil) },
		"short":         func() (*Verifier, error) { return NewVerifier(pub[:31]) },
		"private key":   func() (*Verifier, error) { return NewVerifier(ed25519.PublicKey(priv)) },
		"hex garbage":   func() (*Verifier, error) { return NewVerifierFromHex("xyz") },
		"hex wrong len": func() (*Verifier, error) { return NewVerifierFromHex(hex.EncodeToString(priv)) },
	}
	for name, fn := range verifierCases {
		if v, err := fn(); !errors.Is(err, ErrInvalidKey) || v != nil {
			t.Errorf("verifier %s: (%v, %v), want (nil, ErrInvalidKey)", name, v, err)
		}
	}
}

func TestConcurrentSignVerify(t *testing.T) {
	s, v := newTestPair(t)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := range 64 {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			tok, _, err := s.SignAccessToken(Claims{UserID: id, Handle: "h", DeviceID: "d"}, time.Minute)
			if err != nil {
				errs <- err
				return
			}
			c, err := v.VerifyAccessToken(tok)
			if err != nil {
				errs <- err
				return
			}
			if c.UserID != id {
				errs <- errors.New("user id mismatch")
			}
		}(int64(i + 1))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestGenerateOpaqueToken(t *testing.T) {
	const n = 1000
	seenRaw := make(map[string]struct{}, n)
	seenHash := make(map[string]struct{}, n)
	ones := 0
	for range n {
		raw, hash, err := GenerateOpaqueToken()
		if err != nil {
			t.Fatalf("GenerateOpaqueToken: %v", err)
		}
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			t.Fatalf("token %q is not base64url: %v", raw, err)
		}
		if len(decoded) != OpaqueTokenBytes {
			t.Fatalf("decoded length = %d, want %d", len(decoded), OpaqueTokenBytes)
		}
		if len(raw) != 43 {
			t.Fatalf("raw length = %d, want 43", len(raw))
		}
		if !bytes.Equal(hash, HashToken(raw)) {
			t.Fatal("returned hash does not equal HashToken(raw)")
		}
		if _, dup := seenRaw[raw]; dup {
			t.Fatalf("duplicate token %q", raw)
		}
		if _, dup := seenHash[string(hash)]; dup {
			t.Fatal("duplicate token hash")
		}
		seenRaw[raw] = struct{}{}
		seenHash[string(hash)] = struct{}{}
		for _, b := range decoded {
			ones += bits.OnesCount8(b)
		}
	}
	// 256,000 bits: the expected share of ones is 0.5 with a standard
	// deviation of ~0.001, so ±0.01 is a 10 sigma bound.
	ratio := float64(ones) / float64(n*OpaqueTokenBytes*8)
	if ratio < 0.49 || ratio > 0.51 {
		t.Fatalf("bit balance %.4f outside [0.49, 0.51]", ratio)
	}
}

func TestHashToken(t *testing.T) {
	want := sha256.Sum256([]byte("abc"))
	if got := HashToken("abc"); !bytes.Equal(got, want[:]) {
		t.Fatalf("HashToken = %x, want %x", got, want)
	}
	if bytes.Equal(HashToken("abc"), HashToken("abd")) {
		t.Fatal("distinct inputs produced the same hash")
	}
}

func TestGenerateNumericOTP(t *testing.T) {
	for _, digits := range []int{0, 4, 6, 8, 10} {
		code, hash, err := GenerateNumericOTP(digits)
		if err != nil {
			t.Fatalf("digits %d: %v", digits, err)
		}
		wantLen := digits
		if digits == 0 {
			wantLen = DefaultOTPDigits
		}
		if len(code) != wantLen {
			t.Fatalf("digits %d: code %q has length %d", digits, code, len(code))
		}
		for _, r := range code {
			if r < '0' || r > '9' {
				t.Fatalf("code %q contains non-digit", code)
			}
		}
		if !bytes.Equal(hash, HashToken(code)) {
			t.Fatal("OTP hash does not equal HashToken(code)")
		}
	}

	for _, digits := range []int{-1, 1, 3, 11, 100} {
		if _, _, err := GenerateNumericOTP(digits); err == nil {
			t.Errorf("digits %d: expected error", digits)
		}
	}
}

func TestGenerateNumericOTPDistribution(t *testing.T) {
	const n = 10000
	var counts [DefaultOTPDigits][10]int
	for range n {
		code, _, err := GenerateNumericOTP(DefaultOTPDigits)
		if err != nil {
			t.Fatal(err)
		}
		for i, r := range code {
			counts[i][r-'0']++
		}
	}
	// Each bucket expects 1000 with a standard deviation of 30; [800, 1200]
	// is a >6 sigma bound, so this only fails for a biased generator.
	for pos := range counts {
		for d, c := range counts[pos] {
			if c < 800 || c > 1200 {
				t.Errorf("position %d digit %d count %d outside [800, 1200]", pos, d, c)
			}
		}
	}
}

func TestVerifyOTP(t *testing.T) {
	code, hash, err := GenerateNumericOTP(DefaultOTPDigits)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyOTP(code, hash) {
		t.Fatal("valid code rejected")
	}

	wrong := []byte(code)
	wrong[len(wrong)-1] = '0' + (wrong[len(wrong)-1]-'0'+1)%10
	cases := map[string]struct {
		code string
		hash []byte
	}{
		"wrong code":     {string(wrong), hash},
		"prefix":         {code[:5], hash},
		"extra digit":    {code + "0", hash},
		"empty code":     {"", hash},
		"empty hash":     {code, nil},
		"truncated hash": {code, hash[:16]},
		"empty both":     {"", HashToken("")},
		"raw code hash":  {code, []byte(code)},
	}
	for name, c := range cases {
		if VerifyOTP(c.code, c.hash) {
			t.Errorf("%s: VerifyOTP returned true", name)
		}
	}

	// The caller's hash slice must not be modified.
	before := bytes.Clone(hash)
	VerifyOTP(string(wrong), hash)
	if !bytes.Equal(before, hash) {
		t.Fatal("VerifyOTP mutated hash")
	}
}
