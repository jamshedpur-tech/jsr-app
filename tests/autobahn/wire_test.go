package wire_test

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

type peer struct {
	*testing.T
	net.Conn
	r *bufio.Reader
}

var be = binary.BigEndian

func (p *peer) must(err error) {
	p.Helper()
	if err != nil {
		p.Fatal(err)
	}
}

func dial(t *testing.T) *peer {
	c, e := net.DialTimeout("tcp", "127.0.0.1:8081", time.Second)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { c.Close() })
	p := &peer{t, c, bufio.NewReader(c)}
	p.must(c.SetDeadline(time.Now().Add(8 * time.Second)))
	key := make([]byte, 16)
	rand.Read(key)
	nonce := base64.StdEncoding.EncodeToString(key)
	_, e = fmt.Fprintf(c, "GET /ws HTTP/1.1\r\nHost: 127.0.0.1:8081\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n", nonce)
	p.must(e)
	res, e := http.ReadResponse(p.r, nil)
	p.must(e)
	digest := sha1.Sum([]byte(nonce + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if res.StatusCode != 101 || res.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(digest[:]) {
		t.Fatal("bad upgrade", res.Status)
	}
	return p
}

// First byte includes FIN so tests can interleave control and continuation frames.
func (p *peer) send(first byte, b []byte) {
	h := []byte{first}
	switch n := len(b); {
	case n < 126:
		h = append(h, 128|byte(n))
	case n <= 65535:
		h = be.AppendUint16(append(h, 254), uint16(n))
	default:
		h = be.AppendUint64(append(h, 255), uint64(n))
	}
	mask := make([]byte, 4)
	rand.Read(mask)
	h = append(h, mask...)
	for i, v := range b {
		h = append(h, v^mask[i%4])
	}
	_, e := p.Write(h)
	p.must(e)
}

func (p *peer) take(n int) []byte {
	b := make([]byte, n)
	_, e := io.ReadFull(p.r, b)
	p.must(e)
	return b
}

func (p *peer) recv(op byte) []byte {
	p.Helper()
	h := p.take(2)
	if h[0] != 128|op || h[1]&128 != 0 {
		p.Fatalf("want FIN opcode %d, got %x", op, h)
	}
	n := uint64(h[1])
	switch n {
	case 126:
		n = uint64(be.Uint16(p.take(2)))
	case 127:
		n = be.Uint64(p.take(8))
	}
	if n > 1<<20 || op >= 8 && n > 125 {
		p.Fatal("bad length", n)
	}
	return p.take(int(n))
}

func (p *peer) closed(code uint16) {
	p.Helper()
	b := p.recv(8)
	if len(b) < 2 || be.Uint16(b) != code {
		p.Fatalf("want close %d, got %q", code, b)
	}
	if code != 1000 {
		p.send(0x88, b)
	}
}

func (p *peer) encode(m proto.Message) []byte {
	b, e := proto.Marshal(m)
	p.must(e)
	return b
}

func (p *peer) server() *pb.ServerFrame {
	f := new(pb.ServerFrame)
	p.must(proto.Unmarshal(p.recv(2), f))
	return f
}

const user = 51001

func (p *peer) login() {
	s, e := auth.NewSigner(ed25519.NewKeyFromSeed(make([]byte, 32)))
	p.must(e)
	token, _, e := s.SignAccessToken(auth.Claims{UserID: user, DeviceID: "wire", Handle: "wire"}, time.Minute)
	p.must(e)
	p.send(0x82, p.encode(&pb.ClientFrame{Payload: &pb.ClientFrame_Auth{Auth: &pb.AuthRequest{AccessToken: token}}}))
	if p.server().GetAuthOk().GetUserId() != user {
		p.Fatal("auth failed")
	}
}

func TestFragmentedBinary(t *testing.T) {
	p := dial(t)
	p.login()
	b := p.encode(&pb.ClientFrame{Payload: &pb.ClientFrame_Ping{Ping: &pb.PingFrame{ClientTimeMs: 42}}})
	p.send(2, b[:1])
	ping := bytes.Repeat([]byte{255}, 125)
	p.send(0x89, ping)
	if !bytes.Equal(p.recv(10), ping) {
		t.Fatal("pong payload")
	}
	p.send(0x80, b[1:])
	if p.server().GetPong().GetClientTimeMs() != 42 {
		t.Fatal("binary reassembly")
	}
	p.send(0x88, be.AppendUint16(nil, 1000))
	p.closed(1000)
}

func TestPolicies(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first byte
		body  []byte
		code  uint16
	}{
		{"utf8", 0x81, []byte("नमस्ते"), 1003},
		{"invalidUTF8Text", 0x81, []byte{0xc3, 0x28}, 1003},
		{"malformedProtobuf", 0x82, []byte{255}, 1003},
		{"orphanContinuation", 0x80, nil, 1002},
		{"fragmentedPing", 9, nil, 1002},
		{"oversized", 0x82, make([]byte, (1<<20)+1), 1009},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := dial(t)
			p.login()
			p.send(tc.first, tc.body)
			p.closed(tc.code)
		})
	}
	p := dial(t)
	p.send(0x81, []byte("login"))
	p.closed(1008)
}

func TestUnmaskedClient(t *testing.T) {
	p := dial(t)
	p.login()
	_, err := p.Write([]byte{0x89, 0})
	p.must(err)
	// RFC 6455 allows immediate transport close for an unmasked frame.
	if _, err = p.r.Peek(1); err == io.EOF {
		return
	}
	p.must(err)
	p.closed(1002)
}

func TestLargeBinary(t *testing.T) {
	p := dial(t)
	p.login()
	b := p.encode(&pb.ClientFrame{Payload: &pb.ClientFrame_Ping{Ping: &pb.PingFrame{ClientTimeMs: 7}}})
	b = protowire.AppendTag(b, 100, protowire.BytesType)
	p.send(0x82, protowire.AppendBytes(b, make([]byte, 256<<10)))
	if p.server().GetPong().GetClientTimeMs() != 7 {
		t.Fatal("large message")
	}
}

func TestSlowConsumer(t *testing.T) {
	p := dial(t)
	p.login()
	nc, e := nats.Connect(nats.DefaultURL)
	p.must(e)
	defer nc.Close()
	// Hold reads long enough to fill kernel buffers and the 64-entry queue,
	// then drain before the one-second write deadline.
	body := p.encode(&pb.ServerFrame{Payload: &pb.ServerFrame_MessageCreated{MessageCreated: &pb.MessageCreated{Message: &pb.Message{Body: strings.Repeat("x", 64<<10)}}}})
	time.Sleep(50 * time.Millisecond)
	for range 192 {
		p.must(nc.Publish(natsub.UserDirect(user), body))
	}
	p.must(nc.FlushTimeout(time.Second))
	time.Sleep(100 * time.Millisecond)
	for range 192 {
		f := p.server()
		if r := f.GetForceResync(); r != nil {
			if r.Reason != "slow_consumer" || r.RetryAfterMs != 1000 {
				t.Fatal(r)
			}
			p.closed(4008)
			return
		}
		if f.GetMessageCreated() == nil {
			t.Fatal("unexpected frame")
		}
	}
	t.Fatal("no ForceResync")
}
