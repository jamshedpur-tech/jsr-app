//go:build security

package security

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"aidanwoods.dev/go-paseto"
	"github.com/coder/websocket"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"google.golang.org/protobuf/proto"
)

// client talks Protobuf over HTTP to one service from a fixed loopback
// source address. core-api keys its rate limits on the client IP, so every
// test uses its own 127.0.0.x address and never drains another test's bucket.
type client struct {
	t     *testing.T
	base  string
	hc    *http.Client
	token string
}

func newClient(t *testing.T, base, sourceIP string) *client {
	t.Helper()
	dialer := &net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(sourceIP)}}
	tr := &http.Transport{DialContext: dialer.DialContext, MaxIdleConnsPerHost: 64, Proxy: nil}
	t.Cleanup(tr.CloseIdleConnections)
	return &client{t: t, base: base, hc: &http.Client{Timeout: 20 * time.Second, Transport: tr}}
}

// as returns a copy of c that sends token as its Bearer credential.
func (c *client) as(token string) *client {
	cp := *c
	cp.token = token
	return &cp
}

type response struct {
	status int
	header http.Header
	body   []byte
}

// errorCode returns the "code" of an httpx JSON error body.
func (r response) errorCode() string {
	var e struct{ Code string }
	_ = json.Unmarshal(r.body, &e)
	return e.Code
}

// do sends in (nil for no body) and decodes a 2xx body into out when non-nil.
func (c *client) do(method, path string, in, out proto.Message, hdr ...string) response {
	c.t.Helper()
	r, err := c.try(method, path, in, hdr...)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	if out != nil && r.status/100 == 2 {
		if err := proto.Unmarshal(r.body, out); err != nil {
			c.t.Fatalf("%s %s: decode %T: %v", method, path, out, err)
		}
	}
	return r
}

// try is do without decoding or failing the test, safe to call from
// goroutines other than the test's own.
func (c *client) try(method, path string, in proto.Message, hdr ...string) (response, error) {
	var body io.Reader
	if in != nil {
		b, err := proto.Marshal(in)
		if err != nil {
			return response{}, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.base+path, body)
	if err != nil {
		return response{}, err
	}
	req.Header.Set("Accept", httpx.ContentTypeProto)
	if in != nil {
		req.Header.Set("Content-Type", httpx.ContentTypeProto)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return response{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return response{}, fmt.Errorf("read body: %w", err)
	}
	return response{status: res.StatusCode, header: res.Header, body: b}, nil
}

// expect fails the test unless the call returned want.
func (c *client) expect(want int, method, path string, in, out proto.Message) response {
	c.t.Helper()
	r := c.do(method, path, in, out)
	if r.status != want {
		c.t.Fatalf("%s %s: status %d, want %d; body %q", method, path, r.status, want, truncate(r.body))
	}
	return r
}

func truncate(b []byte) string {
	if len(b) > 300 {
		return string(b[:300]) + "..."
	}
	return string(b)
}

// devLogin signs in through the APP_ENV=dev Google shortcut
// ("dev:<email>:<name>"), creating the account on first use.
func (c *client) devLogin(email, device string) *pb.AuthTokens {
	c.t.Helper()
	out := new(pb.AuthTokens)
	c.expect(http.StatusOK, "POST", "/v1/auth/google",
		&pb.GoogleAuthRequest{IdToken: "dev:" + email + ":Security Suite", DeviceId: device}, out)
	if out.AccessToken == "" || out.RefreshToken == "" || out.GetUser().GetId() <= 0 {
		c.t.Fatalf("dev login %s: incomplete tokens %v", email, out)
	}
	return out
}

func testEmail(name string) string { return name + "." + runID + "@security.test" }

func uuidV4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// ---------------------------------------------------------------------------
// PASETO crafting

// tokenSpec describes a v4.public token signed with an arbitrary key and
// arbitrary registered claims, to build tokens pkg/auth.Signer refuses to.
type tokenSpec struct {
	key           ed25519.PrivateKey
	iss, aud, sub string
	did, handle   string
	iat, nbf, exp time.Time
	footer        []byte
}

func validSpec(key ed25519.PrivateKey, userID int64, device string) tokenSpec {
	now := time.Now()
	return tokenSpec{
		key: key, iss: pkgauth.Issuer, aud: pkgauth.Audience, sub: itoa(userID),
		did: device, handle: "attacker", iat: now, nbf: now, exp: now.Add(10 * time.Minute),
	}
}

func (s tokenSpec) sign(t *testing.T) string {
	t.Helper()
	sk, err := paseto.NewV4AsymmetricSecretKeyFromEd25519(s.key)
	if err != nil {
		t.Fatal(err)
	}
	tok := paseto.NewToken()
	if s.iss != "" {
		tok.SetIssuer(s.iss)
	}
	if s.aud != "" {
		tok.SetAudience(s.aud)
	}
	if s.sub != "" {
		tok.SetSubject(s.sub)
	}
	tok.SetIssuedAt(s.iat)
	tok.SetNotBefore(s.nbf)
	tok.SetExpiration(s.exp)
	tok.SetString("handle", s.handle)
	if s.did != "" {
		tok.SetString("did", s.did)
	}
	if s.footer != nil {
		tok.SetFooter(s.footer)
	}
	return tok.V4Sign(sk, nil)
}

const v4PublicHeader = "v4.public."

// splitV4 returns the signed JSON message and the 64-byte signature.
func splitV4(t *testing.T, token string) (msg, sig []byte) {
	t.Helper()
	body, ok := strings.CutPrefix(token, v4PublicHeader)
	if !ok {
		t.Fatalf("not a v4.public token: %q", token)
	}
	body, _, _ = strings.Cut(body, ".")
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || len(raw) <= ed25519.SignatureSize {
		t.Fatalf("decode token body: %v", err)
	}
	n := len(raw) - ed25519.SignatureSize
	return raw[:n], raw[n:]
}

func joinV4(msg, sig []byte) string {
	return v4PublicHeader + base64.RawURLEncoding.EncodeToString(append(append([]byte(nil), msg...), sig...))
}

// impersonate rewrites the "sub" claim of a genuine token to victimID while
// keeping the original signature. If the IDs differ in length it flips one
// bit of the subject instead, which is still a single-claim forgery.
func impersonate(t *testing.T, token string, attackerID, victimID int64) string {
	t.Helper()
	msg, sig := splitV4(t, token)
	from, to := []byte(`"sub":"`+itoa(attackerID)+`"`), []byte(`"sub":"`+itoa(victimID)+`"`)
	if !bytes.Contains(msg, from) {
		t.Fatalf("subject claim not found in %s", msg)
	}
	if len(from) == len(to) {
		msg = bytes.Replace(msg, from, to, 1)
	} else {
		i := bytes.Index(msg, from) + len(from) - 2
		msg = append([]byte(nil), msg...)
		msg[i] ^= 0x01
	}
	return joinV4(msg, sig)
}

// flipSignatureBit flips the lowest bit of the last signature byte.
func flipSignatureBit(t *testing.T, token string) string {
	t.Helper()
	msg, sig := splitV4(t, token)
	sig = append([]byte(nil), sig...)
	sig[len(sig)-1] ^= 0x01
	return joinV4(msg, sig)
}

// ---------------------------------------------------------------------------
// WebSocket

// wsAuth opens a gateway-ws session from sourceIP, sends one binary
// ClientFrame{auth} and returns the first server frame or the close status.
func wsAuth(t *testing.T, wsURL, sourceIP, token, device string) (*pb.ServerFrame, websocket.StatusCode) {
	t.Helper()
	conn := wsDial(t, wsURL, sourceIP)
	defer conn.CloseNow()
	frame := &pb.ClientFrame{Seq: 1, Payload: &pb.ClientFrame_Auth{Auth: &pb.AuthRequest{AccessToken: token, DeviceId: device}}}
	return wsSendAndRead(t, conn, frame)
}

func wsDial(t *testing.T, wsURL, sourceIP string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, res, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: newClient(t, "", sourceIP).hc})
	if err != nil {
		status := 0
		if res != nil {
			status = res.StatusCode
		}
		t.Fatalf("dial %s: %v (HTTP %d)", wsURL, err, status)
	}
	return conn
}

// wsSendAndRead writes frame and returns the next ServerFrame, or the close
// status when the server closes the connection instead.
func wsSendAndRead(t *testing.T, conn *websocket.Conn, frame *pb.ClientFrame) (*pb.ServerFrame, websocket.StatusCode) {
	t.Helper()
	if frame != nil {
		b, err := proto.Marshal(frame)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Write(t.Context(), websocket.MessageBinary, b); err != nil {
			t.Fatalf("ws write: %v", err)
		}
	}
	return wsRead(t, conn)
}

func wsRead(t *testing.T, conn *websocket.Conn) (*pb.ServerFrame, websocket.StatusCode) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		code := websocket.CloseStatus(err)
		if code == -1 {
			t.Fatalf("ws read: %v", err)
		}
		return nil, code
	}
	f := new(pb.ServerFrame)
	if err := proto.Unmarshal(data, f); err != nil {
		t.Fatalf("ws decode: %v", err)
	}
	return f, -1
}
