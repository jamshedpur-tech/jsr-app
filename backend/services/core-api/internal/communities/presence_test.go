package communities

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valkey-io/valkey-go"
)

// respServer is a minimal RESP2 server: MGET answers from a fixed key set and
// every other command gets +OK. It records the keys of each MGET.
type respServer struct {
	ln     net.Listener
	online map[string]bool

	mu    sync.Mutex
	mgets [][]string
}

func startRESPServer(t *testing.T, online ...string) *respServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &respServer{ln: ln, online: map[string]bool{}}
	for _, k := range online {
		s.online[k] = true
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *respServer) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	for {
		args, err := readCommand(r)
		if err != nil {
			return
		}
		switch strings.ToUpper(args[0]) {
		case "MGET":
			s.mu.Lock()
			s.mgets = append(s.mgets, args[1:])
			s.mu.Unlock()
			fmt.Fprintf(w, "*%d\r\n", len(args)-1)
			for _, k := range args[1:] {
				if s.online[k] {
					w.WriteString("$1\r\n1\r\n")
				} else {
					w.WriteString("$-1\r\n")
				}
			}
		case "PING":
			w.WriteString("+PONG\r\n")
		default:
			w.WriteString("+OK\r\n")
		}
		if r.Buffered() == 0 { // flush once per pipelined batch
			if err := w.Flush(); err != nil {
				return
			}
		}
	}
}

func readCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(line, "*") {
		return nil, fmt.Errorf("unexpected %q", line)
	}
	n, err := strconv.Atoi(strings.TrimSpace(line[1:]))
	if err != nil || n < 1 {
		return nil, fmt.Errorf("bad array header %q", line)
	}
	args := make([]string, n)
	for i := range args {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		size, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(hdr, "$")))
		if err != nil {
			return nil, fmt.Errorf("bad bulk header %q", hdr)
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args[i] = string(buf[:size])
	}
	return args, nil
}

func newTestValkey(t *testing.T, addr string) valkey.Client {
	t.Helper()
	client, err := valkey.NewClient(valkey.ClientOption{
		InitAddress:       []string{addr},
		AlwaysRESP2:       true,
		DisableCache:      true,
		ForceSingleClient: true,
	})
	if err != nil {
		t.Fatalf("valkey client: %v", err)
	}
	t.Cleanup(client.Close)
	return client
}

func TestValkeyPresenceMGET(t *testing.T) {
	srv := startRESPServer(t, "p:7", "p:300", "p:599")
	p := NewValkeyPresence(newTestValkey(t, srv.ln.Addr().String()))

	ids := make([]int64, 600) // more than two MGET chunks
	for i := range ids {
		ids[i] = int64(i)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	online, err := p.Online(ctx, ids)
	if err != nil {
		t.Fatalf("Online: %v", err)
	}
	if len(online) != len(ids) {
		t.Fatalf("len %d", len(online))
	}
	for i, on := range online {
		want := i == 7 || i == 300 || i == 599
		if on != want {
			t.Fatalf("user %d online=%v, want %v", i, on, want)
		}
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.mgets) != 3 {
		t.Fatalf("MGET commands = %d, want 3 chunks", len(srv.mgets))
	}
	total := 0
	for _, keys := range srv.mgets {
		if len(keys) > mgetChunk {
			t.Fatalf("MGET with %d keys exceeds chunk %d", len(keys), mgetChunk)
		}
		total += len(keys)
	}
	if total != len(ids) || srv.mgets[0][0] != "p:0" || srv.mgets[2][len(srv.mgets[2])-1] != "p:599" {
		t.Fatalf("keys total=%d first=%q", total, srv.mgets[0][0])
	}
}

func TestValkeyPresenceEmptyAndNil(t *testing.T) {
	if _, ok := NewValkeyPresence(nil).(NoPresence); !ok {
		t.Fatal("nil client must fall back to NoPresence")
	}
	online, err := NoPresence{}.Online(context.Background(), []int64{1, 2})
	if err != nil || len(online) != 2 || online[0] || online[1] {
		t.Fatalf("NoPresence = %v, %v", online, err)
	}
	srv := startRESPServer(t)
	p := NewValkeyPresence(newTestValkey(t, srv.ln.Addr().String()))
	if online, err := p.Online(context.Background(), nil); err != nil || len(online) != 0 {
		t.Fatalf("empty = %v, %v", online, err)
	}
}

func TestValkeyPresenceUnavailable(t *testing.T) {
	srv := startRESPServer(t)
	client := newTestValkey(t, srv.ln.Addr().String())
	p := NewValkeyPresence(client)
	client.Close()
	online, err := p.Online(context.Background(), []int64{1, 2, 3})
	if err == nil {
		t.Fatal("closed client returned no error")
	}
	if len(online) != 3 || online[0] || online[1] || online[2] {
		t.Fatalf("failed lookup = %v, want all offline", online)
	}
}
