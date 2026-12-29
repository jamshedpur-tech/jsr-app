package suppress

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeValkey is a minimal RESP3 server: enough of HELLO, CLIENT, PING and
// MGET for valkey-go to connect and run presence lookups, so the tests
// exercise the real client and the exact commands on the wire.
type fakeValkey struct {
	ln   net.Listener
	data map[string]string

	mu    sync.Mutex
	calls [][]string
	mode  int
}

const (
	modeNormal = iota
	modeError  // MGET replies with an error
	modeShort  // MGET replies with a single nil element
)

func newFakeValkey(t *testing.T, data map[string]string) *fakeValkey {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeValkey{ln: ln, data: data}
	go f.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeValkey) addr() string { return f.ln.Addr().String() }

func (f *fakeValkey) setMode(m int) {
	f.mu.Lock()
	f.mode = m
	f.mu.Unlock()
}

func (f *fakeValkey) mgets() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeValkey) serve() {
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.handle(conn)
	}
}

func (f *fakeValkey) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	for {
		args, err := readCommand(r)
		if err != nil {
			return
		}
		f.reply(w, args)
		// Flush only when no pipelined command is waiting, like a real
		// server batching replies.
		if r.Buffered() == 0 {
			if err := w.Flush(); err != nil {
				return
			}
		}
	}
}

func (f *fakeValkey) reply(w *bufio.Writer, args []string) {
	switch strings.ToUpper(args[0]) {
	case "HELLO":
		w.WriteString("%3\r\n+server\r\n+valkey\r\n+version\r\n+9.0.0\r\n+proto\r\n:3\r\n")
	case "PING":
		w.WriteString("+PONG\r\n")
	case "MGET":
		f.mu.Lock()
		f.calls = append(f.calls, slices.Clone(args[1:]))
		mode := f.mode
		f.mu.Unlock()
		switch mode {
		case modeError:
			w.WriteString("-ERR injected failure\r\n")
		case modeShort:
			w.WriteString("*1\r\n_\r\n")
		default:
			fmt.Fprintf(w, "*%d\r\n", len(args)-1)
			for _, k := range args[1:] {
				if v, ok := f.data[k]; ok {
					fmt.Fprintf(w, "$%d\r\n%s\r\n", len(v), v)
				} else {
					w.WriteString("_\r\n")
				}
			}
		}
	default: // CLIENT SETINFO, QUIT, ...
		w.WriteString("+OK\r\n")
	}
}

// readCommand reads one RESP array of bulk strings.
func readCommand(r *bufio.Reader) ([]string, error) {
	line, err := readLine(r)
	if err != nil {
		return nil, err
	}
	if len(line) < 2 || line[0] != '*' {
		return nil, errors.New("fake valkey: expected array")
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil || n < 1 {
		return nil, errors.New("fake valkey: bad array length")
	}
	args := make([]string, n)
	for i := range args {
		hdr, err := readLine(r)
		if err != nil {
			return nil, err
		}
		if len(hdr) < 2 || hdr[0] != '$' {
			return nil, errors.New("fake valkey: expected bulk string")
		}
		size, err := strconv.Atoi(hdr[1:])
		if err != nil || size < 0 {
			return nil, errors.New("fake valkey: bad bulk length")
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args[i] = string(buf[:size])
	}
	return args, nil
}

func readLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(line, "\r\n"), nil
}
