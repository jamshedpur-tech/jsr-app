//go:build security

package security

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

// ===========================================================================
// 1. PASETO tampering and forgery
// ===========================================================================

type attack struct {
	name        string
	token       string
	wantExpired bool // the verifier must also report ErrTokenExpired
	wantNotYet  bool // the verifier must also report ErrTokenNotYetValid
}

// forgeries derives every tampered token from one genuine token of userID
// and from specs signed with the real or an attacker key.
func forgeries(t *testing.T, realKey, attackerKey []byte, genuine string, userID, victimID int64, device string) []attack {
	t.Helper()
	spec := func(mut func(*tokenSpec)) string {
		s := validSpec(realKey, userID, device)
		mut(&s)
		return s.sign(t)
	}
	now := time.Now()
	body := strings.TrimPrefix(genuine, v4PublicHeader)
	return []attack{
		{name: "forged Ed25519 signature (attacker key)", token: validSpec(attackerKey, userID, device).sign(t)},
		{name: "forged Ed25519 signature impersonating victim", token: validSpec(attackerKey, victimID, device).sign(t)},
		{name: "modified payload bit (sub rewritten to victim)", token: impersonate(t, genuine, userID, victimID)},
		{name: "modified signature bit", token: flipSignatureBit(t, genuine)},
		{name: "footer appended after signing", token: genuine + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"kid":"evil"}`))},
		{name: "expired", wantExpired: true, token: spec(func(s *tokenSpec) {
			s.iat, s.nbf, s.exp = now.Add(-30*time.Minute), now.Add(-30*time.Minute), now.Add(-time.Minute)
		})},
		{name: "not yet valid", wantNotYet: true, token: spec(func(s *tokenSpec) {
			s.nbf, s.exp = now.Add(10*time.Minute), now.Add(20*time.Minute)
		})},
		{name: "wrong issuer", token: spec(func(s *tokenSpec) { s.iss = "evil.example" })},
		{name: "wrong audience", token: spec(func(s *tokenSpec) { s.aud = "jsr-admin" })},
		{name: "missing audience", token: spec(func(s *tokenSpec) { s.aud = "" })},
		{name: "missing device claim", token: spec(func(s *tokenSpec) { s.did = "" })},
		{name: "non-numeric subject", token: spec(func(s *tokenSpec) { s.sub = "admin" })},
		{name: "zero subject", token: spec(func(s *tokenSpec) { s.sub = "0" })},
		{name: "header swapped to v4.local", token: "v4.local." + body},
		{name: "header downgraded to v2.public", token: "v2.public." + body},
		{name: "empty token", token: ""},
		{name: "garbage", token: "not-a-paseto"},
	}
}

func TestPASETOTamperingAndForgery(t *testing.T) {
	const device = "sec-paseto-device"
	_, attackerKey, err := pkgauth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("pkg/auth verifier", func(t *testing.T) {
		pub, priv, err := pkgauth.GenerateKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		signer, _ := pkgauth.NewSigner(priv)
		verifier, _ := pkgauth.NewVerifier(pub)
		const attackerID, victimID = 7_000_000_000_000_000_001, 7_000_000_000_000_000_002
		genuine, _, err := signer.SignAccessToken(pkgauth.Claims{UserID: attackerID, Handle: "attacker", DeviceID: device}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if c, err := verifier.VerifyAccessToken(genuine); err != nil || c.UserID != attackerID {
			t.Fatalf("control: genuine token rejected: %v", err)
		}
		if c, err := verifier.VerifyAccessToken(validSpec(priv, attackerID, device).sign(t)); err != nil || c.UserID != attackerID {
			t.Fatalf("control: crafted token with valid claims rejected: %v", err)
		}
		for _, a := range forgeries(t, priv, attackerKey, genuine, attackerID, victimID, device) {
			t.Run(a.name, func(t *testing.T) {
				c, err := verifier.VerifyAccessToken(a.token)
				if !errors.Is(err, pkgauth.ErrInvalidToken) {
					t.Fatalf("accepted (claims %+v, err %v)", c, err)
				}
				if a.wantExpired && !errors.Is(err, pkgauth.ErrTokenExpired) {
					t.Errorf("err %v does not wrap ErrTokenExpired", err)
				}
				if a.wantNotYet && !errors.Is(err, pkgauth.ErrTokenNotYetValid) {
					t.Errorf("err %v does not wrap ErrTokenNotYetValid", err)
				}
			})
		}
	})

	t.Run("services", func(t *testing.T) {
		s := needStack(t)
		const ip = "127.0.0.10"
		s.resetRateLimits(t, ip)
		core := newClient(t, s.coreDev, ip)
		media := newClient(t, s.mediaWorker, ip)
		attacker := core.devLogin(testEmail("paseto-attacker"), device)
		victim := core.devLogin(testEmail("paseto-victim"), device)
		aid, vid := attacker.User.Id, victim.User.Id
		presign := &pb.PresignMediaRequest{Purpose: "chat", ContentType: "image/webp", ContentLength: 1024}

		// Controls: the genuine token and a crafted token with valid claims
		// signed by the real key are accepted everywhere, so each rejection
		// below is caused by its single mutation.
		crafted := validSpec(s.priv, aid, device).sign(t)
		for name, tok := range map[string]string{"genuine": attacker.AccessToken, "crafted-valid": crafted} {
			boot := new(pb.BootstrapResponse)
			core.as(tok).expect(http.StatusOK, "GET", "/v1/bootstrap", nil, boot)
			if boot.GetUser().GetId() != aid {
				t.Fatalf("control %s: bootstrap user %d, want %d", name, boot.GetUser().GetId(), aid)
			}
			media.as(tok).expect(http.StatusOK, "POST", "/v1/media/presign", presign, nil)
			f, code := wsAuth(t, s.gatewayWS, ip, tok, device)
			if f.GetAuthOk().GetUserId() != aid {
				t.Fatalf("control %s: gateway-ws did not authenticate (frame %v, close %d)", name, f, code)
			}
		}

		for _, a := range forgeries(t, s.priv, attackerKey, attacker.AccessToken, aid, vid, device) {
			t.Run(a.name, func(t *testing.T) {
				r := core.as(a.token).do("GET", "/v1/bootstrap", nil, nil)
				if r.status != http.StatusUnauthorized || !strings.EqualFold(r.header.Get("WWW-Authenticate"), "Bearer") {
					t.Errorf("core-api GET /v1/bootstrap: status %d WWW-Authenticate %q, want 401 Bearer", r.status, r.header.Get("WWW-Authenticate"))
				}
				if r := media.as(a.token).do("POST", "/v1/media/presign", presign, nil); r.status != http.StatusUnauthorized {
					t.Errorf("media-worker POST /v1/media/presign: status %d, want 401", r.status)
				}
				if f, code := wsAuth(t, s.gatewayWS, ip, a.token, device); code != websocket.StatusPolicyViolation {
					t.Errorf("gateway-ws auth: frame %v close %d, want close 1008", f, code)
				}
			})
		}

		t.Run("gateway-ws refuses ?token= and ?access_token= before upgrade", func(t *testing.T) {
			hc := newClient(t, "", ip).hc
			for _, param := range []string{"token", "access_token"} {
				u := s.gatewayWS + "?" + param + "=" + attacker.AccessToken
				conn, res, err := websocket.Dial(t.Context(), u, &websocket.DialOptions{HTTPClient: hc})
				if err == nil {
					conn.CloseNow()
					t.Fatalf("?%s= upgraded", param)
				}
				if res == nil || res.StatusCode != http.StatusBadRequest {
					t.Errorf("?%s=: response %v, want HTTP 400", param, res)
				}
			}
		})

		t.Run("core-api ignores ?access_token=", func(t *testing.T) {
			core.expect(http.StatusUnauthorized, "GET", "/v1/bootstrap?access_token="+attacker.AccessToken, nil, nil)
		})

		t.Run("gateway-ws rejects text-frame auth and device mismatch", func(t *testing.T) {
			conn := wsDial(t, s.gatewayWS, ip)
			defer conn.CloseNow()
			frame, _ := proto.Marshal(&pb.ClientFrame{Payload: &pb.ClientFrame_Auth{Auth: &pb.AuthRequest{AccessToken: attacker.AccessToken}}})
			if err := conn.Write(t.Context(), websocket.MessageText, frame); err != nil {
				t.Fatal(err)
			}
			if f, code := wsRead(t, conn); code != websocket.StatusPolicyViolation {
				t.Errorf("text frame auth: frame %v close %d, want 1008", f, code)
			}
			if f, code := wsAuth(t, s.gatewayWS, ip, attacker.AccessToken, "someone-elses-device"); code != websocket.StatusPolicyViolation {
				t.Errorf("device mismatch: frame %v close %d, want 1008", f, code)
			}
		})
	})
}

// ===========================================================================
// 2. Refresh token replay theft detection
// ===========================================================================

func TestRefreshTokenReplayRevokesFamily(t *testing.T) {
	s := needStack(t)
	const ip = "127.0.0.20"
	s.resetRateLimits(t, ip)
	core := newClient(t, s.coreDev, ip)
	email := testEmail("refresh-victim")
	refresh := func(raw, device string) (response, *pb.AuthTokens) {
		out := new(pb.AuthTokens)
		r := core.do("POST", "/v1/auth/refresh", &pb.RefreshTokenRequest{RefreshToken: raw, DeviceId: device}, out)
		return r, out
	}
	family := func(raw string) (id int64, total, live int) {
		t.Helper()
		ctx := t.Context()
		if err := s.devDB.QueryRow(ctx, "SELECT family_id FROM refresh_tokens WHERE token_hash=$1", pkgauth.HashToken(raw)).Scan(&id); err != nil {
			t.Fatalf("family of token: %v", err)
		}
		if err := s.devDB.QueryRow(ctx, "SELECT count(*), count(*) FILTER (WHERE revoked_at IS NULL) FROM refresh_tokens WHERE family_id=$1", id).Scan(&total, &live); err != nil {
			t.Fatal(err)
		}
		return id, total, live
	}

	phone := core.devLogin(email, "sec-phone")
	tablet := core.devLogin(email, "sec-tablet") // independent family, same user

	r, rotated := refresh(phone.RefreshToken, "sec-phone")
	if r.status != http.StatusOK || rotated.RefreshToken == "" || rotated.RefreshToken == phone.RefreshToken {
		t.Fatalf("first rotation: status %d, new token %q", r.status, rotated.RefreshToken)
	}
	if _, total, live := family(phone.RefreshToken); total != 2 || live != 1 {
		t.Fatalf("after rotation: family has %d tokens, %d live; want 2 and 1", total, live)
	}

	// The thief replays the already-rotated token.
	if r, _ := refresh(phone.RefreshToken, "sec-phone"); r.status != http.StatusUnauthorized {
		t.Fatalf("replay of rotated token: status %d, want 401", r.status)
	}
	famID, total, live := family(phone.RefreshToken)
	if live != 0 {
		t.Fatalf("after replay: family %d still has %d of %d tokens live, want 0", famID, live, total)
	}
	// The legitimate holder's newer token is dead too.
	if r, _ := refresh(rotated.RefreshToken, "sec-phone"); r.status != http.StatusUnauthorized {
		t.Fatalf("refresh with newest token after theft detection: status %d, want 401", r.status)
	}

	// Revocation is scoped to the stolen family.
	if r, _ := refresh(tablet.RefreshToken, "sec-phone"); r.status != http.StatusUnauthorized {
		t.Fatalf("refresh bound to another device: status %d, want 401", r.status)
	}
	r, tablet2 := refresh(tablet.RefreshToken, "sec-tablet")
	if r.status != http.StatusOK {
		t.Fatalf("unrelated family after theft detection: status %d, want 200", r.status)
	}

	// Logout revokes the family as well.
	core.expect(http.StatusNoContent, "POST", "/v1/auth/logout", &pb.LogoutRequest{RefreshToken: tablet2.RefreshToken, DeviceId: "sec-tablet"}, nil)
	if r, _ := refresh(tablet2.RefreshToken, "sec-tablet"); r.status != http.StatusUnauthorized {
		t.Fatalf("refresh after logout: status %d, want 401", r.status)
	}
	if r, _ := refresh("forged-"+tablet2.RefreshToken, "sec-tablet"); r.status != http.StatusUnauthorized {
		t.Fatalf("refresh with unknown token: status %d, want 401", r.status)
	}
}

// ===========================================================================
// 3. OTP brute force and production leak guard
// ===========================================================================

func TestOTPBruteForceAndProdLeakGuard(t *testing.T) {
	s := needStack(t)

	t.Run("dev control returns dev_otp_hint", func(t *testing.T) {
		const ip = "127.0.0.21"
		s.resetRateLimits(t, ip)
		out := new(pb.OtpRequestResponse)
		newClient(t, s.coreDev, ip).expect(http.StatusOK, "POST", "/v1/auth/otp/request", &pb.OtpRequest{Email: testEmail("otp-dev")}, out)
		if out.DevOtpHint == nil || len(out.GetDevOtpHint()) != 6 {
			t.Fatalf("dev instance returned no hint (%v); the prod checks below would be vacuous", out)
		}
	})

	t.Run("prod never returns dev_otp_hint", func(t *testing.T) {
		const ip = "127.0.0.22"
		s.resetRateLimits(t, ip)
		prod := newClient(t, s.coreProd, ip)
		for _, accept := range []string{httpx.ContentTypeProto, httpx.ContentTypeJSON} {
			email := testEmail("otp-prod-" + strings.ReplaceAll(accept, "/", "-"))
			r := prod.do("POST", "/v1/auth/otp/request", &pb.OtpRequest{Email: email}, nil, "Accept", accept)
			if r.status != http.StatusOK {
				t.Fatalf("%s: status %d body %q, want 200 via fake Resend", accept, r.status, truncate(r.body))
			}
			code, mailed := s.resend.code(email)
			if !mailed {
				t.Fatalf("%s: no OTP mail reached Resend", accept)
			}
			if bytes.Contains(r.body, []byte(code)) || bytes.Contains(r.body, []byte("devOtpHint")) || bytes.Contains(r.body, []byte("dev_otp_hint")) {
				t.Fatalf("%s: prod response leaks the OTP: %q", accept, r.body)
			}
			if accept == httpx.ContentTypeProto {
				var resp pb.OtpRequestResponse
				if err := proto.Unmarshal(r.body, &resp); err != nil || resp.DevOtpHint != nil {
					t.Fatalf("decoded prod response carries dev_otp_hint=%v (err %v)", resp.DevOtpHint, err)
				}
			}
			// The mailed code works, so the prod path is real and not just failing closed.
			out := new(pb.AuthTokens)
			prod.expect(http.StatusOK, "POST", "/v1/auth/otp/verify", &pb.OtpVerifyRequest{Email: email, Otp: code, DeviceId: "sec-prod"}, out)
		}
		if refused := s.resend.refusedDestinations(); len(refused) > 0 {
			t.Errorf("prod core-api attempted unexpected egress: %v", refused)
		}
	})

	t.Run("prod rejects dev: Google tokens", func(t *testing.T) {
		const ip = "127.0.0.23"
		s.resetRateLimits(t, ip)
		req := &pb.GoogleAuthRequest{IdToken: "dev:" + testEmail("google-dev") + ":Mallory", DeviceId: "sec-google"}
		if r := newClient(t, s.coreProd, ip).do("POST", "/v1/auth/google", req, nil); r.status != http.StatusUnauthorized {
			t.Fatalf("prod accepted dev: token: status %d body %q", r.status, truncate(r.body))
		}
		var n int
		if err := s.prodDB.QueryRow(t.Context(), "SELECT count(*) FROM users WHERE email=$1", testEmail("google-dev")).Scan(&n); err != nil || n != 0 {
			t.Fatalf("prod created %d accounts for the dev: token (err %v)", n, err)
		}
		// Control: the same token works in dev, so prod's 401 is the guard.
		newClient(t, s.coreDev, ip).expect(http.StatusOK, "POST", "/v1/auth/google", req, nil)
	})

	t.Run("five failed attempts lock out and survive re-request", func(t *testing.T) {
		const ip = "127.0.0.24"
		s.resetRateLimits(t, ip)
		core := newClient(t, s.coreDev, ip)
		email := testEmail("otp-bruteforce")
		out := new(pb.OtpRequestResponse)
		core.expect(http.StatusOK, "POST", "/v1/auth/otp/request", &pb.OtpRequest{Email: email}, out)
		code := out.GetDevOtpHint()
		n, err := strconv.Atoi(code)
		if err != nil {
			t.Fatalf("dev hint %q is not numeric", code)
		}
		verify := func(otp string) int {
			return core.do("POST", "/v1/auth/otp/verify", &pb.OtpVerifyRequest{Email: email, Otp: otp, DeviceId: "sec-brute"}, nil).status
		}
		for i := 1; i <= 5; i++ {
			if st := verify(fmt.Sprintf("%06d", (n+i)%1_000_000)); st != http.StatusUnauthorized {
				t.Fatalf("wrong guess %d: status %d, want 401", i, st)
			}
		}
		if st := verify(code); st != http.StatusUnauthorized {
			t.Fatalf("correct code after 5 failures: status %d, want 401 (locked)", st)
		}
		var attempts int
		var hash []byte
		if err := s.devDB.QueryRow(t.Context(), "SELECT attempts, code_hash FROM email_otps WHERE email=$1", email).Scan(&attempts, &hash); err != nil {
			t.Fatal(err)
		}
		if attempts != 5 {
			t.Fatalf("attempts = %d, want 5", attempts)
		}

		// Re-request after the 60 s per-email window: the lock must hold and
		// no fresh code may be issued.
		s.expireOTPRequestLimit(t, email)
		r := core.do("POST", "/v1/auth/otp/request", &pb.OtpRequest{Email: email}, nil)
		if r.status != http.StatusTooManyRequests || bytes.Contains(r.body, []byte("dev_otp_hint")) || bytes.Contains(r.body, []byte("devOtpHint")) {
			t.Fatalf("re-request while locked: status %d body %q, want 429 without a hint", r.status, truncate(r.body))
		}
		var attempts2 int
		var hash2 []byte
		if err := s.devDB.QueryRow(t.Context(), "SELECT attempts, code_hash FROM email_otps WHERE email=$1", email).Scan(&attempts2, &hash2); err != nil {
			t.Fatal(err)
		}
		if attempts2 != 5 || !bytes.Equal(hash, hash2) {
			t.Fatalf("re-request reset the lock: attempts %d, code replaced %v", attempts2, !bytes.Equal(hash, hash2))
		}
		if st := verify(code); st != http.StatusUnauthorized {
			t.Fatalf("correct code after re-request: status %d, want 401", st)
		}
		var users int
		if err := s.devDB.QueryRow(t.Context(), "SELECT count(*) FROM users WHERE email=$1", email).Scan(&users); err != nil || users != 0 {
			t.Fatalf("locked-out email has %d accounts (err %v), want 0", users, err)
		}
	})
}

// ===========================================================================
// 4. Cross-community IDOR and RBAC escalation
// ===========================================================================

// fixture is a private community with an owner, a regular member and an
// outsider who belongs only to the seeded default community.
type fixture struct {
	owner, member, outsider *client
	ownerID, memberID       int64
	community               *pb.Community
	general, announce       int64
	ownerMsg, memberMsg     *pb.Message
	secret                  string
}

func newFixture(t *testing.T, s *stack, ip, slug string, public bool) *fixture {
	t.Helper()
	s.resetRateLimits(t, ip)
	base := newClient(t, s.coreDev, ip)
	f := &fixture{secret: "confidential-" + slug}
	ownerTok := base.devLogin(testEmail(slug+"-owner"), "sec-owner")
	memberTok := base.devLogin(testEmail(slug+"-member"), "sec-member")
	outsiderTok := base.devLogin(testEmail(slug+"-outsider"), "sec-outsider")
	f.owner, f.member, f.outsider = base.as(ownerTok.AccessToken), base.as(memberTok.AccessToken), base.as(outsiderTok.AccessToken)
	f.ownerID, f.memberID = ownerTok.User.Id, memberTok.User.Id

	f.community = new(pb.Community)
	f.owner.expect(http.StatusCreated, "POST", "/v1/communities", &pb.CreateCommunityRequest{
		Slug: "sec-" + slug + "-" + runID, Name: "Security " + slug, IsPublic: public,
	}, f.community)
	boot := new(pb.BootstrapResponse)
	f.owner.expect(http.StatusOK, "GET", "/v1/bootstrap", nil, boot)
	for _, ch := range boot.Channels {
		if ch.CommunityId == f.community.Id && ch.Name == "general" {
			f.general = ch.Id
		}
	}
	if f.general == 0 {
		t.Fatal("default #general channel not found in owner bootstrap")
	}
	ann := new(pb.Channel)
	f.owner.expect(http.StatusCreated, "POST", fmt.Sprintf("/v1/communities/%d/channels", f.community.Id),
		&pb.CreateChannelRequest{Name: "announcements", Kind: pb.ChannelKind_CHANNEL_KIND_ANNOUNCEMENT}, ann)
	f.announce = ann.Id
	f.member.expect(http.StatusOK, "POST", "/v1/communities/join",
		&pb.JoinCommunityRequest{Target: &pb.JoinCommunityRequest_InviteCode{InviteCode: f.community.InviteCode}}, nil)

	f.ownerMsg = new(pb.Message)
	f.owner.expect(http.StatusCreated, "POST", "/v1/messages", sendReq(f.general, f.secret+" from owner"), f.ownerMsg)
	f.memberMsg = new(pb.Message)
	f.member.expect(http.StatusCreated, "POST", "/v1/messages", sendReq(f.general, f.secret+" from member"), f.memberMsg)
	return f
}

func sendReq(channel int64, body string, mentions ...int64) *pb.SendMessageRequest {
	return &pb.SendMessageRequest{ChannelId: channel, ClientNonce: uuidV4(), Body: body, Mentions: mentions}
}

func TestCrossCommunityIDORAndRBAC(t *testing.T) {
	s := needStack(t)
	f := newFixture(t, s, "127.0.0.30", "idor", false)
	comm, g, ann := f.community.Id, f.general, f.announce

	type probe struct {
		name         string
		method, path string
		in           proto.Message
		want         int
	}
	// Community-scoped endpoints answer 403. Channel- and message-scoped
	// endpoints answer 404 because messages.Store.ChannelAccess deliberately
	// makes "not a member" indistinguishable from "no such channel", so
	// channel IDs of private communities cannot be probed. Both deny access;
	// the assertion pins the exact code so a regression in either direction
	// is caught.
	outsiderProbes := []probe{
		{"POST /v1/sync (foreign channel)", "POST", "/v1/sync",
			&pb.SyncRequest{Cursors: []*pb.SyncChannelCursor{{ChannelId: g}}}, http.StatusForbidden},
		{"POST /v1/sync (readable + foreign channel batch)", "POST", "/v1/sync",
			&pb.SyncRequest{Cursors: []*pb.SyncChannelCursor{{ChannelId: 101}, {ChannelId: g}}}, http.StatusForbidden},
		{"GET /v1/communities/{id}/members", "GET", fmt.Sprintf("/v1/communities/%d/members", comm), nil, http.StatusForbidden},
		{"POST /v1/communities/{id}/channels", "POST", fmt.Sprintf("/v1/communities/%d/channels", comm),
			&pb.CreateChannelRequest{Name: "pwned", Kind: pb.ChannelKind_CHANNEL_KIND_TEXT}, http.StatusForbidden},
		{"POST /v1/communities/join (private by id)", "POST", "/v1/communities/join",
			&pb.JoinCommunityRequest{Target: &pb.JoinCommunityRequest_CommunityId{CommunityId: comm}}, http.StatusNotFound},
		{"GET /v1/channels/{id}/history", "GET", fmt.Sprintf("/v1/channels/%d/history", g), nil, http.StatusNotFound},
		{"POST /v1/messages", "POST", "/v1/messages", sendReq(g, "outsider injection"), http.StatusNotFound},
		{"PATCH /v1/messages/{id}", "PATCH", fmt.Sprintf("/v1/messages/%d", f.memberMsg.Id),
			&pb.EditMessageRequest{ChannelId: g, Body: "outsider edit"}, http.StatusNotFound},
		{"DELETE /v1/messages/{id}", "DELETE", fmt.Sprintf("/v1/messages/%d?channel_id=%d", f.memberMsg.Id, g), nil, http.StatusNotFound},
		{"PUT /v1/messages/{id}/reactions", "PUT", fmt.Sprintf("/v1/messages/%d/reactions", f.memberMsg.Id),
			&pb.ToggleReactionRequest{ChannelId: g, Emoji: "👀"}, http.StatusNotFound},
		{"POST /v1/channels/{id}/read", "POST", fmt.Sprintf("/v1/channels/%d/read", g), &pb.AckReadRequest{ChannelId: g}, http.StatusNotFound},
	}
	t.Run("non-member", func(t *testing.T) {
		// Control: the outsider can sync the seeded channel it does belong to.
		f.outsider.expect(http.StatusOK, "POST", "/v1/sync", &pb.SyncRequest{Cursors: []*pb.SyncChannelCursor{{ChannelId: 101}}}, nil)
		for _, p := range outsiderProbes {
			t.Run(fmt.Sprintf("%s -> %d", p.name, p.want), func(t *testing.T) {
				r := f.outsider.do(p.method, p.path, p.in, nil)
				if r.status != p.want {
					t.Errorf("status %d, want %d; body %q", r.status, p.want, truncate(r.body))
				}
				if bytes.Contains(r.body, []byte(f.secret)) {
					t.Errorf("response leaks private message content")
				}
			})
		}
		t.Run("gateway-ws subscribe to foreign channel -> FORBIDDEN", func(t *testing.T) {
			if code := wsSubscribe(t, s, "127.0.0.30", f.outsider.token, g); code != pb.ErrorCode_ERROR_CODE_FORBIDDEN {
				t.Fatalf("error code %v, want FORBIDDEN", code)
			}
			// Control: the member may subscribe.
			if code := wsSubscribe(t, s, "127.0.0.30", f.member.token, g); code != pb.ErrorCode_ERROR_CODE_UNSPECIFIED {
				t.Fatalf("member subscribe: error %v", code)
			}
		})
	})

	t.Run("regular member", func(t *testing.T) {
		memberProbes := []probe{
			{"POST /v1/communities/{id}/channels", "POST", fmt.Sprintf("/v1/communities/%d/channels", comm),
				&pb.CreateChannelRequest{Name: "member-made", Kind: pb.ChannelKind_CHANNEL_KIND_TEXT}, http.StatusForbidden},
			{"POST /v1/messages in announcement channel (kind=1)", "POST", "/v1/messages", sendReq(ann, "fake announcement"), http.StatusForbidden},
			{"DELETE others' message", "DELETE", fmt.Sprintf("/v1/messages/%d?channel_id=%d", f.ownerMsg.Id, g), nil, http.StatusForbidden},
			{"PATCH others' message", "PATCH", fmt.Sprintf("/v1/messages/%d", f.ownerMsg.Id),
				&pb.EditMessageRequest{ChannelId: g, Body: "rewritten by member"}, http.StatusForbidden},
		}
		for _, p := range memberProbes {
			t.Run(fmt.Sprintf("%s -> %d", p.name, p.want), func(t *testing.T) {
				if r := f.member.do(p.method, p.path, p.in, nil); r.status != p.want {
					t.Errorf("status %d, want %d; body %q", r.status, p.want, truncate(r.body))
				}
			})
		}
		// The owner's message is untouched and controls show the same
		// requests succeed with the right role.
		hist := new(pb.HistoryResponse)
		f.owner.expect(http.StatusOK, "GET", fmt.Sprintf("/v1/channels/%d/history", g), nil, hist)
		idx := slices.IndexFunc(hist.Messages, func(m *pb.Message) bool { return m.Id == f.ownerMsg.Id })
		if idx < 0 || hist.Messages[idx].Deleted || hist.Messages[idx].Body != f.ownerMsg.Body {
			t.Fatalf("owner message changed by member probes: %v", hist.Messages)
		}
		f.owner.expect(http.StatusCreated, "POST", "/v1/messages", sendReq(ann, "real announcement"), nil)
		f.owner.expect(http.StatusNoContent, "DELETE", fmt.Sprintf("/v1/messages/%d?channel_id=%d", f.memberMsg.Id, g), nil, nil)
		f.member.expect(http.StatusOK, "GET", fmt.Sprintf("/v1/communities/%d/members", comm), nil, nil)
	})
}

// wsSubscribe authenticates on gateway-ws, asks for channel and returns the
// ErrorFrame code answering the subscribe (UNSPECIFIED when it succeeded).
func wsSubscribe(t *testing.T, s *stack, ip, token string, channel int64) pb.ErrorCode {
	t.Helper()
	conn := wsDial(t, s.gatewayWS, ip)
	defer conn.CloseNow()
	return subscribeChannel(t, conn, token, channel)
}

func subscribeChannel(t *testing.T, conn *websocket.Conn, token string, channel int64) pb.ErrorCode {
	t.Helper()
	f, code := wsSendAndRead(t, conn, &pb.ClientFrame{Seq: 1, Payload: &pb.ClientFrame_Auth{Auth: &pb.AuthRequest{AccessToken: token}}})
	if f.GetAuthOk() == nil {
		t.Fatalf("gateway-ws auth failed: frame %v close %d", f, code)
	}
	frames := []*pb.ClientFrame{
		{Seq: 2, Payload: &pb.ClientFrame_Subscribe{Subscribe: &pb.SubscribeChannelsRequest{ChannelIds: []int64{channel}}}},
		{Seq: 3, Payload: &pb.ClientFrame_Ping{Ping: &pb.PingFrame{ClientTimeMs: 1}}},
	}
	for _, fr := range frames {
		b, _ := proto.Marshal(fr)
		if err := conn.Write(t.Context(), websocket.MessageBinary, b); err != nil {
			t.Fatal(err)
		}
	}
	for {
		f, code := wsRead(t, conn)
		switch {
		case f == nil:
			t.Fatalf("gateway-ws closed with %d", code)
		case f.GetError() != nil && f.GetError().RefSeq == 2:
			return f.GetError().Code
		case f.GetPong() != nil:
			return pb.ErrorCode_ERROR_CODE_UNSPECIFIED
		}
	}
}

// ===========================================================================
// 5. Shadowban isolation
// ===========================================================================

func TestShadowbanIsolation(t *testing.T) {
	s := needStack(t)
	const ip = "127.0.0.31"
	s.resetRateLimits(t, ip)
	ctx := t.Context()
	base := newClient(t, s.coreDev, ip)
	ownerTok := base.devLogin(testEmail("sb-owner"), "sec-owner")
	bannedTok := base.devLogin(testEmail("sb-banned"), "sec-banned")
	witnessTok := base.devLogin(testEmail("sb-witness"), "sec-witness")
	owner, banned, witness := base.as(ownerTok.AccessToken), base.as(bannedTok.AccessToken), base.as(witnessTok.AccessToken)
	ownerID, bannedID := ownerTok.User.Id, bannedTok.User.Id

	comm := new(pb.Community)
	owner.expect(http.StatusCreated, "POST", "/v1/communities", &pb.CreateCommunityRequest{Slug: "sec-sb-" + runID, Name: "Shadowban", IsPublic: true}, comm)
	for _, c := range []*client{banned, witness} {
		c.expect(http.StatusOK, "POST", "/v1/communities/join", &pb.JoinCommunityRequest{Target: &pb.JoinCommunityRequest_CommunityId{CommunityId: comm.Id}}, nil)
	}
	var g int64
	if err := s.devDB.QueryRow(ctx, "SELECT id FROM channels WHERE community_id=$1 AND name='general'", comm.Id).Scan(&g); err != nil {
		t.Fatal(err)
	}

	chanSub, err := s.nc.SubscribeSync(natsub.ChannelMsg(g))
	if err != nil {
		t.Fatal(err)
	}
	defer chanSub.Unsubscribe()
	pushSub, err := s.nc.SubscribeSync(natsub.NotifyPush)
	if err != nil {
		t.Fatal(err)
	}
	defer pushSub.Unsubscribe()

	conn := wsDial(t, s.gatewayWS, ip)
	defer conn.CloseNow()
	if code := subscribeChannel(t, conn, witness.token, g); code != pb.ErrorCode_ERROR_CODE_UNSPECIFIED {
		t.Fatalf("witness subscribe: %v", code)
	}

	// Control: a normal message travels outbox -> relay -> NATS -> gateway-ws.
	x := new(pb.Message)
	owner.expect(http.StatusCreated, "POST", "/v1/messages", sendReq(g, "owner control"), x)
	if got := nextCreated(t, chanSub); got != x.Id {
		t.Fatalf("control broadcast carried message %d, want %d", got, x.Id)
	}

	frame, closeCode := wsRead(t, conn)
	if frame.GetMessageCreated().GetMessage().GetId() != x.Id {
		t.Fatalf("expected owner control on witness socket, got %v (close %d)", frame, closeCode)
	}

	if _, err := s.devDB.Exec(ctx, "UPDATE users SET is_shadowbanned=TRUE WHERE id=$1", bannedID); err != nil {
		t.Fatal(err)
	}
	var outboxBefore, lastBefore int64
	var mentionsBefore int
	if err := s.devDB.QueryRow(ctx, "SELECT coalesce(max(id),0) FROM event_outbox").Scan(&outboxBefore); err != nil {
		t.Fatal(err)
	}
	if err := s.devDB.QueryRow(ctx, "SELECT last_message_id FROM channels WHERE id=$1", g).Scan(&lastBefore); err != nil {
		t.Fatal(err)
	}
	if err := s.devDB.QueryRow(ctx, "SELECT coalesce(sum(mention_count),0) FROM read_states WHERE user_id=$1", ownerID).Scan(&mentionsBefore); err != nil {
		t.Fatal(err)
	}

	// The shadowbanned user sends (mentioning the owner), edits, reacts on
	// their own and on another member's message, then deletes. Every call
	// succeeds from their point of view.
	y := new(pb.Message)
	banned.expect(http.StatusCreated, "POST", "/v1/messages", sendReq(g, "spam from the shadows", ownerID), y)
	banned.expect(http.StatusOK, "PATCH", fmt.Sprintf("/v1/messages/%d", y.Id), &pb.EditMessageRequest{ChannelId: g, Body: "edited spam", Mentions: []int64{ownerID}}, nil)
	banned.expect(http.StatusOK, "PUT", fmt.Sprintf("/v1/messages/%d/reactions", y.Id), &pb.ToggleReactionRequest{ChannelId: g, Emoji: "👍"}, nil)
	banned.expect(http.StatusOK, "PUT", fmt.Sprintf("/v1/messages/%d/reactions", x.Id), &pb.ToggleReactionRequest{ChannelId: g, Emoji: "🔥"}, nil)
	historyPath := fmt.Sprintf("/v1/channels/%d/history", g)
	checkWitness := func(t *testing.T, messages []*pb.Message) {
		t.Helper()
		foundControl := false
		for _, m := range messages {
			if m.Id == y.Id || m.AuthorId == bannedID {
				t.Errorf("witness sees shadowbanned message %d (deleted=%v)", m.Id, m.Deleted)
			}
			if m.Id == x.Id {
				foundControl = true
				if slices.ContainsFunc(m.Reactions, func(r *pb.ReactionCount) bool { return r.Emoji == "🔥" }) {
					t.Errorf("witness sees shadowbanned reaction on %d", x.Id)
				}
			}
		}
		if !foundControl {
			t.Error("witness did not receive owner control")
		}
	}

	t.Run("history before deletion", func(t *testing.T) {
		own := new(pb.HistoryResponse)
		banned.expect(http.StatusOK, "GET", historyPath, nil, own)
		if !slices.ContainsFunc(own.Messages, func(m *pb.Message) bool {
			return m.Id == y.Id && !m.Deleted && m.Body == "edited spam"
		}) {
			t.Error("author cannot see the live edited message")
		}
		hist := new(pb.HistoryResponse)
		witness.expect(http.StatusOK, "GET", historyPath, nil, hist)
		checkWitness(t, hist.Messages)
	})

	t.Run("sync before deletion", func(t *testing.T) {
		delta := new(pb.SyncResponse)
		witness.expect(http.StatusOK, "POST", "/v1/sync", &pb.SyncRequest{
			Cursors: []*pb.SyncChannelCursor{{ChannelId: g}},
		}, delta)
		if len(delta.Channels) != 1 || delta.Channels[0].ChannelId != g {
			t.Fatalf("expected one sync page for channel %d", g)
		}
		checkWitness(t, delta.Channels[0].Messages)
	})

	t.Run("websocket before deletion", func(t *testing.T) {
		// A pong confirms the socket is still live. The outbox and ordered
		// NATS checks below also catch events still waiting for the relay.
		f, code := wsSendAndRead(t, conn, &pb.ClientFrame{Seq: 4, Payload: &pb.ClientFrame_Ping{Ping: &pb.PingFrame{ClientTimeMs: 2}}})
		if f.GetPong() == nil {
			t.Fatalf("expected pong on witness socket, got %v (close %d)", f, code)
		}
	})

	banned.expect(http.StatusNoContent, "DELETE", fmt.Sprintf("/v1/messages/%d?channel_id=%d", y.Id, g), nil, nil)

	t.Run("database writes succeed", func(t *testing.T) {
		var body string
		var edited, deleted bool
		if err := s.devDB.QueryRow(ctx, "SELECT body, edited_at IS NOT NULL, deleted_at IS NOT NULL FROM messages WHERE channel_id=$1 AND id=$2", g, y.Id).
			Scan(&body, &edited, &deleted); err != nil {
			t.Fatalf("shadowbanned message not stored: %v", err)
		}
		if body != "edited spam" || !edited || !deleted {
			t.Fatalf("message row: body %q edited %v deleted %v", body, edited, deleted)
		}
		var reactions int
		if err := s.devDB.QueryRow(ctx, "SELECT count(*) FROM message_reactions WHERE channel_id=$1 AND user_id=$2", g, bannedID).Scan(&reactions); err != nil || reactions != 2 {
			t.Fatalf("stored reactions = %d (err %v), want 2", reactions, err)
		}
	})

	t.Run("zero outbox events and no fan-out side effects", func(t *testing.T) {
		var rows []string
		r, err := s.devDB.Query(ctx, "SELECT subject FROM event_outbox WHERE id > $1", outboxBefore)
		if err != nil {
			t.Fatal(err)
		}
		if rows, err = pgx.CollectRows(r, pgx.RowTo[string]); err != nil {
			t.Fatal(err)
		}
		if len(rows) != 0 {
			t.Fatalf("shadowbanned actions wrote %d outbox rows: %v", len(rows), rows)
		}
		var last int64
		var mentions int
		_ = s.devDB.QueryRow(ctx, "SELECT last_message_id FROM channels WHERE id=$1", g).Scan(&last)
		_ = s.devDB.QueryRow(ctx, "SELECT coalesce(sum(mention_count),0) FROM read_states WHERE user_id=$1", ownerID).Scan(&mentions)
		if last != lastBefore || mentions != mentionsBefore {
			t.Fatalf("channel last_message_id %d->%d, owner mentions %d->%d; want unchanged", lastBefore, last, mentionsBefore, mentions)
		}
	})

	t.Run("history after deletion", func(t *testing.T) {
		hist := new(pb.HistoryResponse)
		witness.expect(http.StatusOK, "GET", historyPath, nil, hist)
		checkWitness(t, hist.Messages)
		own := new(pb.HistoryResponse)
		banned.expect(http.StatusOK, "GET", historyPath, nil, own)
		if !slices.ContainsFunc(own.Messages, func(m *pb.Message) bool { return m.Id == y.Id }) {
			t.Fatal("shadowbanned author does not see their own message")
		}
	})

	t.Run("no NATS broadcast or push precedes the next real message", func(t *testing.T) {
		// The relay publishes in outbox ID order, so if any shadowbanned
		// event had escaped it would arrive before this control message.
		z := new(pb.Message)
		witness.expect(http.StatusCreated, "POST", "/v1/messages", sendReq(g, "witness control"), z)
		if got := nextCreated(t, chanSub); got != z.Id {
			t.Fatalf("first broadcast after the ban carried message %d, want witness control %d", got, z.Id)
		}
		if msg, err := chanSub.NextMsg(500 * time.Millisecond); err == nil {
			t.Fatalf("unexpected extra broadcast on %s: %d bytes", msg.Subject, len(msg.Data))
		}
		for {
			msg, err := pushSub.NextMsg(200 * time.Millisecond)
			if err != nil {
				break
			}
			var f pb.ServerFrame
			if proto.Unmarshal(msg.Data, &f) == nil && f.GetMessageCreated().GetMessage().GetChannelId() == g {
				t.Fatalf("push notification emitted for channel %d: %v", g, &f)
			}
		}
	})
}

// nextCreated waits for the next MessageCreated frame on sub and returns its
// message ID; any other frame type fails the test.
func nextCreated(t *testing.T, sub *nats.Subscription) int64 {
	t.Helper()
	msg, err := sub.NextMsg(10 * time.Second)
	if err != nil {
		t.Fatalf("no broadcast on %s: %v", sub.Subject, err)
	}
	var f pb.ServerFrame
	if err := proto.Unmarshal(msg.Data, &f); err != nil || f.GetMessageCreated() == nil {
		t.Fatalf("broadcast on %s is not MessageCreated: %v (err %v)", sub.Subject, &f, err)
	}
	return f.GetMessageCreated().GetMessage().GetId()
}

// ===========================================================================
// 6. R2 MIME spoofing and avatar hijack
// ===========================================================================

func riffWebP() []byte {
	b := append([]byte("RIFF\x24\x00\x00\x00WEBPVP8L\x18\x00\x00\x00\x2f\x00\x00\x00"), make([]byte, 40)...)
	return b
}

func ftyp(major string, compat ...string) []byte {
	box := []byte{0, 0, 0, byte(16 + 4*len(compat))}
	box = append(box, "ftyp"+major+"\x00\x00\x00\x00"...)
	for _, c := range compat {
		box = append(box, c...)
	}
	return append(box, make([]byte, 48)...)
}

func pad(s string) []byte { return append([]byte(s), make([]byte, 64)...) }

var (
	payloadWebP     = riffWebP()
	payloadAVIF     = ftyp("avif", "avif", "mif1", "miaf", "MA1B")
	payloadHEIC     = ftyp("heic", "mif1", "heic")
	payloadHTML     = pad("<!DOCTYPE html><html><body><script>fetch('/steal?c='+document.cookie)</script></body></html>")
	payloadSVG      = pad(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(document.domain)"></svg>`)
	payloadELF      = pad("\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\xb7\x00")
	payloadPNG      = pad("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00")
	payloadWAVE     = pad("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00")
	payloadRIFF     = []byte("RIFF\x00\x00\x00\x00")
	payloadHTMLRIFF = pad("RIFF\x00\x00\x00\x00<html><script>alert(1)</script>")
)

func TestMediaMIMESpoofingAndAvatarHijack(t *testing.T) {
	s := needStack(t)
	const ip = "127.0.0.50"
	s.resetRateLimits(t, ip)
	core := newClient(t, s.coreDev, ip)
	attackerTok := core.devLogin(testEmail("media-attacker"), "sec-media")
	victimTok := core.devLogin(testEmail("media-victim"), "sec-media")
	media := newClient(t, s.mediaWorker, ip).as(attackerTok.AccessToken)
	aid, vid := attackerTok.User.Id, victimTok.User.Id

	t.Run("presign refuses non-image types and sizes", func(t *testing.T) {
		for _, req := range []*pb.PresignMediaRequest{
			{Purpose: "chat", ContentType: "text/html", ContentLength: 100},
			{Purpose: "chat", ContentType: "image/svg+xml", ContentLength: 100},
			{Purpose: "chat", ContentType: "image/png", ContentLength: 100},
			{Purpose: "chat", ContentType: "application/octet-stream", ContentLength: 100},
			{Purpose: "chat", ContentType: "image/webp; charset=utf-8", ContentLength: 100},
			{Purpose: "chat", ContentType: "IMAGE/WEBP", ContentLength: 100},
			{Purpose: "chat", ContentType: "image/webp", ContentLength: 0},
			{Purpose: "chat", ContentType: "image/webp", ContentLength: 2<<20 + 1},
			{Purpose: "avatar", ContentType: "image/avif", ContentLength: 256<<10 + 1},
			{Purpose: "../avatar", ContentType: "image/webp", ContentLength: 100},
		} {
			if r := media.do("POST", "/v1/media/presign", req, nil); r.status != http.StatusBadRequest {
				t.Errorf("%v: status %d, want 400", req, r.status)
			}
		}
	})

	t.Run("512-byte magic verifier", func(t *testing.T) {
		cases := []struct {
			name, declared, purpose string
			payload                 []byte
			accept                  bool
		}{
			{"HTML as image/webp", "image/webp", "chat", payloadHTML, false},
			{"SVG as image/webp", "image/webp", "chat", payloadSVG, false},
			{"ELF as image/webp", "image/webp", "chat", payloadELF, false},
			{"PNG as image/webp", "image/webp", "chat", payloadPNG, false},
			{"RIFF/WAVE as image/webp", "image/webp", "chat", payloadWAVE, false},
			{"RIFF-prefixed HTML as image/webp", "image/webp", "chat", payloadHTMLRIFF, false},
			{"truncated RIFF as image/webp", "image/webp", "chat", payloadRIFF, false},
			{"AVIF as image/webp", "image/webp", "chat", payloadAVIF, false},
			{"HTML as image/avif", "image/avif", "chat", payloadHTML, false},
			{"ELF as image/avif", "image/avif", "chat", payloadELF, false},
			{"PNG as image/avif", "image/avif", "chat", payloadPNG, false},
			{"HEIC as image/avif", "image/avif", "chat", payloadHEIC, false},
			{"WebP as image/avif", "image/avif", "chat", payloadWebP, false},
			{"HTML as avatar image/webp", "image/webp", "avatar", payloadHTML, false},
			{"WebP header fixture", "image/webp", "chat", payloadWebP, true},
			{"AVIF header fixture", "image/avif", "chat", payloadAVIF, true},
			{"avatar WebP header fixture", "image/webp", "avatar", payloadWebP, true},
		}
		keys := make([]string, len(cases))
		for i, c := range cases {
			keys[i] = upload(t, s, media, c.purpose, c.declared, c.payload)
		}
		for i, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				verified := awaitVerification(t, s, keys[i])
				stored, deleted := s.s3.state(keys[i])
				switch {
				case c.accept && (!verified || !stored || deleted):
					t.Fatalf("header fixture rejected: verified %v stored %v deleted %v", verified, stored, deleted)
				case !c.accept && (verified || stored || !deleted):
					t.Fatalf("spoofed upload survived: verified %v stored %v deleted %v", verified, stored, deleted)
				}
			})
		}
	})

	t.Run("PATCH /v1/users/me refuses another user's avatar_key", func(t *testing.T) {
		victimMedia := newClient(t, s.mediaWorker, ip).as(victimTok.AccessToken)
		victimKey := upload(t, s, victimMedia, "avatar", "image/webp", payloadWebP)
		me := core.as(attackerTok.AccessToken)
		for _, key := range []string{
			victimKey,
			fmt.Sprintf("avatars/%d/stolen.webp", vid),
			fmt.Sprintf("media/%d/stolen.webp", vid),
			fmt.Sprintf("avatars/%d/../%d/stolen.webp", aid, vid),
			fmt.Sprintf("avatars/%d/./../../media/%d/x.webp", aid, vid),
			fmt.Sprintf("/avatars/%d/x.webp", aid),
			fmt.Sprintf("avatars/%d%%2F..%%2F%d/x.webp", aid, vid),
			fmt.Sprintf("avatars/%d", aid),
			fmt.Sprintf("https://evil.example/avatars/%d/x.webp", aid),
		} {
			r := me.do("PATCH", "/v1/users/me", &pb.UpdateProfileRequest{AvatarKey: proto.String(key)}, nil)
			if r.status != http.StatusBadRequest && r.status != http.StatusForbidden {
				t.Errorf("avatar_key %q: status %d, want 400 or 403", key, r.status)
			}
		}
		for _, id := range []int64{aid, vid} {
			var avatar *string
			if err := s.devDB.QueryRow(t.Context(), "SELECT avatar_key FROM users WHERE id=$1", id).Scan(&avatar); err != nil {
				t.Fatal(err)
			}
			if avatar != nil {
				t.Fatalf("user %d avatar_key changed to %q", id, *avatar)
			}
		}
		// Control: the attacker may set a key under their own prefix.
		own := fmt.Sprintf("avatars/%d/own.webp", aid)
		out := new(pb.UserProfile)
		me.expect(http.StatusOK, "PATCH", "/v1/users/me", &pb.UpdateProfileRequest{AvatarKey: proto.String(own)}, out)
		if out.AvatarKey != own {
			t.Fatalf("control: avatar_key %q, want %q", out.AvatarKey, own)
		}
		// Recorded for the QA report: media-worker issues avatar keys as
		// "avatar/<uid>/..." but core-api only accepts "avatars/" and "media/".
		ownUpload := upload(t, s, media, "avatar", "image/webp", payloadWebP)
		r := me.do("PATCH", "/v1/users/me", &pb.UpdateProfileRequest{AvatarKey: proto.String(ownUpload)}, nil)
		t.Logf("NOTE: PATCH /v1/users/me with own presigned avatar key %q -> %d", ownUpload, r.status)
	})
}

// upload presigns, PUTs payload through the presigned URL, closes the 60 s
// PUT window by back-dating the row and queues a verification job.
func upload(t *testing.T, s *stack, media *client, purpose, contentType string, payload []byte) string {
	t.Helper()
	pre := new(pb.PresignMediaResponse)
	media.expect(http.StatusOK, "POST", "/v1/media/presign",
		&pb.PresignMediaRequest{Purpose: purpose, ContentType: contentType, ContentLength: int64(len(payload))}, pre)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, pre.UploadUrl, bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len(payload))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("If-None-Match", "*")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("PUT %s: %d", pre.ObjectKey, res.StatusCode)
	}
	if _, err := s.devDB.Exec(t.Context(), "UPDATE media_objects SET created_at = now() - interval '5 minutes' WHERE object_key=$1", pre.ObjectKey); err != nil {
		t.Fatal(err)
	}
	job, _ := proto.Marshal(&pb.Attachment{ObjectKey: pre.ObjectKey})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := s.js.Publish(ctx, natsub.MediaVerify, job); err != nil {
		t.Fatalf("queue verification: %v", err)
	}
	return pre.ObjectKey
}

// awaitVerification returns true once media-worker marks key verified and
// false once it deletes the pending row.
func awaitVerification(t *testing.T, s *stack, key string) bool {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var verified bool
		err := s.devDB.QueryRow(t.Context(), "SELECT verified FROM media_objects WHERE object_key=$1", key).Scan(&verified)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return false
		case err != nil:
			t.Fatal(err)
		case verified:
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("media-worker did not resolve %s within 30s", key)
	return false
}

// ===========================================================================
// 7. Rate limiting
// ===========================================================================

func TestRateLimiting(t *testing.T) {
	t.Run("httpx token bucket", func(t *testing.T) {
		now := time.Unix(1_800_000_000, 0)
		var mu sync.Mutex
		clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
		lim, err := httpx.NewMemoryRateLimiter(httpx.Limit{Burst: 3, Interval: 2 * time.Second}, clock)
		if err != nil {
			t.Fatal(err)
		}
		h := httpx.RateLimit(lim, httpx.RateLimitOptions{Key: func(*http.Request) string { return "client" }})(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
		call := func() *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
			return w
		}
		for i := range 3 {
			if w := call(); w.Code != http.StatusNoContent {
				t.Fatalf("request %d within burst: %d", i+1, w.Code)
			}
		}
		w := call()
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("request over burst: %d, want 429", w.Code)
		}
		if ra, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || ra < 1 || ra > 2 {
			t.Fatalf("Retry-After %q, want 1..2 seconds", w.Header().Get("Retry-After"))
		}
		if !strings.Contains(w.Body.String(), httpx.CodeRateLimited) {
			t.Fatalf("429 body %q lacks %q", w.Body.String(), httpx.CodeRateLimited)
		}
		mu.Lock()
		now = now.Add(2 * time.Second)
		mu.Unlock()
		if w := call(); w.Code != http.StatusNoContent {
			t.Fatalf("after refill: %d", w.Code)
		}
	})

	t.Run("core-api burst returns 429 with Retry-After", func(t *testing.T) {
		s := needStack(t)
		const ip, other = "127.0.0.40", "127.0.0.41"
		s.resetRateLimits(t, ip)
		s.resetRateLimits(t, other)
		c := newClient(t, s.coreDev, ip)
		const total, workers = 300, 50
		var mu sync.Mutex
		counts := map[int]int{}
		var bad []string
		jobs := make(chan struct{}, total)
		for range total {
			jobs <- struct{}{}
		}
		close(jobs)
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for range jobs {
					r, err := c.try("GET", "/v1/bootstrap", nil)
					mu.Lock()
					if err != nil {
						bad = append(bad, err.Error())
					}
					counts[r.status]++
					if r.status == http.StatusTooManyRequests {
						ra, err := strconv.Atoi(r.header.Get("Retry-After"))
						if err != nil || ra < 1 || r.errorCode() != httpx.CodeRateLimited {
							bad = append(bad, fmt.Sprintf("Retry-After %q code %q", r.header.Get("Retry-After"), r.errorCode()))
						}
					}
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		t.Logf("status counts for %d concurrent requests: %v", total, counts)
		if counts[http.StatusTooManyRequests] == 0 {
			t.Fatal("no request was rate limited")
		}
		if counts[http.StatusUnauthorized] < 100 || counts[http.StatusUnauthorized]+counts[http.StatusTooManyRequests] != total {
			t.Fatalf("unexpected status mix %v", counts)
		}
		if len(bad) > 0 {
			t.Fatalf("malformed 429 responses: %v", bad[:min(len(bad), 5)])
		}
		// Buckets are per client IP.
		newClient(t, s.coreDev, other).expect(http.StatusUnauthorized, "GET", "/v1/bootstrap", nil, nil)
	})

	t.Run("OTP request limit per email", func(t *testing.T) {
		s := needStack(t)
		const ip = "127.0.0.42"
		s.resetRateLimits(t, ip)
		c := newClient(t, s.coreDev, ip)
		email := testEmail("otp-rate-email")
		c.expect(http.StatusOK, "POST", "/v1/auth/otp/request", &pb.OtpRequest{Email: email}, nil)
		r := c.do("POST", "/v1/auth/otp/request", &pb.OtpRequest{Email: email}, nil)
		ra, err := strconv.Atoi(r.header.Get("Retry-After"))
		if r.status != http.StatusTooManyRequests || err != nil || ra < 1 || ra > 60 {
			t.Fatalf("second request: status %d Retry-After %q, want 429 and 1..60", r.status, r.header.Get("Retry-After"))
		}
	})

	t.Run("OTP request limit per IP", func(t *testing.T) {
		s := needStack(t)
		const ip = "127.0.0.43"
		s.resetRateLimits(t, ip)
		c := newClient(t, s.coreDev, ip)
		for i := range 5 {
			c.expect(http.StatusOK, "POST", "/v1/auth/otp/request", &pb.OtpRequest{Email: testEmail(fmt.Sprintf("otp-rate-ip-%d", i))}, nil)
		}
		r := c.do("POST", "/v1/auth/otp/request", &pb.OtpRequest{Email: testEmail("otp-rate-ip-5")}, nil)
		ra, err := strconv.Atoi(r.header.Get("Retry-After"))
		if r.status != http.StatusTooManyRequests || err != nil || ra < 1 || ra > 30 {
			t.Fatalf("sixth request: status %d Retry-After %q, want 429 and 1..30", r.status, r.header.Get("Retry-After"))
		}
	})
}
