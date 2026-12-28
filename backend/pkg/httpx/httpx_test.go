package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/valkey-io/valkey-go"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/sourcecontextpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func quietLogger(buf *bytes.Buffer) *slog.Logger {
	if buf == nil {
		return slog.New(slog.DiscardHandler)
	}
	return slog.New(slog.NewJSONHandler(buf, nil))
}

// echoHandler decodes a StringValue and writes it back.
func echoHandler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in wrapperspb.StringValue
		if err := ReadProto(r, &in, 1<<20); err != nil {
			status, code := ReadErrorStatus(err)
			WriteError(w, status, code, err.Error())
			return
		}
		if err := WriteProto(w, r, http.StatusOK, &in); err != nil {
			t.Errorf("WriteProto: %v", err)
		}
	})
}

func protoBody(t *testing.T, m proto.Message) *bytes.Reader {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b)
}

func TestProtoZstdRoundTrip(t *testing.T) {
	want := wrapperspb.String(strings.Repeat("steel city ", 500))
	req := httptest.NewRequest(http.MethodPost, "/v1/echo", protoBody(t, want))
	req.Header.Set("Content-Type", ContentTypeProto)
	req.Header.Set("Accept", ContentTypeProto)
	req.Header.Set("Accept-Encoding", "gzip, zstd;q=0.9")
	rec := httptest.NewRecorder()
	echoHandler(t).ServeHTTP(rec, req)

	res := rec.Result()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", res.StatusCode, rec.Body)
	}
	if ct := res.Header.Get("Content-Type"); ct != ContentTypeProto {
		t.Fatalf("Content-Type = %q", ct)
	}
	if ce := res.Header.Get("Content-Encoding"); ce != "zstd" {
		t.Fatalf("Content-Encoding = %q, want zstd", ce)
	}
	if vary := strings.Join(res.Header.Values("Vary"), ","); !strings.Contains(vary, "Accept-Encoding") {
		t.Fatalf("Vary = %q", vary)
	}
	raw := rec.Body.Bytes()
	if cl := res.Header.Get("Content-Length"); cl != strconv.Itoa(len(raw)) {
		t.Fatalf("Content-Length = %s, body = %d", cl, len(raw))
	}
	plainLen := proto.Size(want)
	if len(raw) >= plainLen {
		t.Fatalf("compressed %d bytes >= plain %d", len(raw), plainLen)
	}

	dec, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	plain, err := dec.DecodeAll(raw, nil)
	if err != nil {
		t.Fatalf("zstd decode: %v", err)
	}
	var got wrapperspb.StringValue
	if err := proto.Unmarshal(plain, &got); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&got, want) {
		t.Fatal("round-trip mismatch")
	}
}

func TestWriteProtoNoCompression(t *testing.T) {
	tests := []struct {
		name           string
		msg            proto.Message
		acceptEncoding string
	}{
		{"small body", wrapperspb.String("hi"), "zstd"},
		{"zstd not offered", wrapperspb.String(strings.Repeat("x", 4096)), "gzip, br"},
		{"zstd refused", wrapperspb.String(strings.Repeat("x", 4096)), "zstd;q=0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Accept-Encoding", tc.acceptEncoding)
			rec := httptest.NewRecorder()
			if err := WriteProto(rec, req, http.StatusCreated, tc.msg); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusCreated {
				t.Fatalf("status = %d", rec.Code)
			}
			if ce := rec.Header().Get("Content-Encoding"); ce != "" {
				t.Fatalf("Content-Encoding = %q, want none", ce)
			}
			got := &wrapperspb.StringValue{}
			if err := proto.Unmarshal(rec.Body.Bytes(), got); err != nil || !proto.Equal(got, tc.msg) {
				t.Fatalf("decode: %v", err)
			}
		})
	}
}

func TestJSONFallback(t *testing.T) {
	want, err := structpb.NewStruct(map[string]any{"city": "Jamshedpur", "zone": 831001.0, "live": true})
	if err != nil {
		t.Fatal(err)
	}
	jsonBody, err := protojson.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in structpb.Struct
		if err := ReadProto(r, &in, 0); err != nil {
			status, code := ReadErrorStatus(err)
			WriteError(w, status, code, err.Error())
			return
		}
		_ = WriteProto(w, r, http.StatusOK, &in)
	})

	tests := []struct {
		name     string
		ctype    string
		accept   string
		wantJSON bool
	}{
		{"explicit accept json", "application/json; charset=utf-8", "application/json", true},
		{"curl default accept mirrors json request", "application/json", "*/*", true},
		{"no accept mirrors json request", "application/json", "", true},
		{"json request but client wants protobuf", "application/json", ContentTypeProto, false},
		{"q-values prefer json", "application/json", "application/x-protobuf;q=0.5, application/json", true},
		{"tie goes to protobuf", "application/json", "application/json, application/protobuf", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(jsonBody))
			req.Header.Set("Content-Type", tc.ctype)
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			got := &structpb.Struct{}
			ct := rec.Header().Get("Content-Type")
			if tc.wantJSON {
				if !strings.HasPrefix(ct, ContentTypeJSON) {
					t.Fatalf("Content-Type = %q, want JSON", ct)
				}
				err = protojson.Unmarshal(rec.Body.Bytes(), got)
			} else {
				if ct != ContentTypeProto {
					t.Fatalf("Content-Type = %q, want protobuf", ct)
				}
				err = proto.Unmarshal(rec.Body.Bytes(), got)
			}
			if err != nil || !proto.Equal(got, want) {
				t.Fatalf("decode err=%v got=%v", err, got)
			}
		})
	}
}

func TestJSONIgnoresUnknownFields(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"fileName":"chat.proto","fieldFromNewerClient":1}`))
	req.Header.Set("Content-Type", ContentTypeJSON)
	var got sourcecontextpb.SourceContext
	if err := ReadProto(req, &got, 0); err != nil {
		t.Fatalf("ReadProto: %v", err)
	}
	if got.GetFileName() != "chat.proto" {
		t.Fatalf("got %v", &got)
	}
}

func TestReadProtoErrors(t *testing.T) {
	big := wrapperspb.String(strings.Repeat("a", 200))
	bigBytes, _ := proto.Marshal(big)

	tests := []struct {
		name       string
		req        func() *http.Request
		wantErr    error
		wantStatus int
	}{
		{"declared length too large", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(bigBytes))
			r.Header.Set("Content-Type", ContentTypeProto)
			return r
		}, ErrBodyTooLarge, http.StatusRequestEntityTooLarge},
		{"chunked body too large", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(bytes.NewReader(bigBytes)))
			r.ContentLength = -1
			r.Header.Set("Content-Type", ContentTypeProto)
			return r
		}, ErrBodyTooLarge, http.StatusRequestEntityTooLarge},
		{"unsupported content type", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("a=b"))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			return r
		}, ErrUnsupportedMediaType, http.StatusUnsupportedMediaType},
		{"compressed request body", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("x"))
			r.Header.Set("Content-Type", ContentTypeProto)
			r.Header.Set("Content-Encoding", "zstd")
			return r
		}, ErrUnsupportedMediaType, http.StatusUnsupportedMediaType},
		{"malformed protobuf", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte{0x0a, 0xff}))
			r.Header.Set("Content-Type", ContentTypeProto)
			return r
		}, ErrMalformedBody, http.StatusBadRequest},
		{"malformed json", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{"))
			r.Header.Set("Content-Type", ContentTypeJSON)
			return r
		}, ErrMalformedBody, http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var msg wrapperspb.StringValue
			err := ReadProto(tc.req(), &msg, 64)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if status, _ := ReadErrorStatus(err); status != tc.wantStatus {
				t.Fatalf("status = %d, want %d", status, tc.wantStatus)
			}
		})
	}
}

func TestReadProtoDefaultsToProtobuf(t *testing.T) {
	want := wrapperspb.String("no content-type")
	req := httptest.NewRequest(http.MethodPost, "/", protoBody(t, want))
	var got wrapperspb.StringValue
	if err := ReadProto(req, &got, 0); err != nil || !proto.Equal(&got, want) {
		t.Fatalf("err=%v got=%v", err, &got)
	}
}

func TestWriteError(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Encoding", "zstd") // stale header must be removed
	WriteError(rec, http.StatusTeapot, "brew_failed", `bad "kettle"`)
	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Header().Get("Content-Encoding") != "" || !strings.HasPrefix(rec.Header().Get("Content-Type"), ContentTypeJSON) {
		t.Fatalf("headers = %v", rec.Header())
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "brew_failed" || body.Message != `bad "kettle"` {
		t.Fatalf("body = %+v", body)
	}
}

func TestPanicRecovery(t *testing.T) {
	var logs bytes.Buffer
	log := quietLogger(&logs)
	h := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("kaboom")
	}), RequestID, Logger(log), Recover(log))

	req := httptest.NewRequest(http.MethodGet, "/v1/bootstrap", nil)
	req.Header.Set(RequestIDHeader, "req-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Code != CodeInternal {
		t.Fatalf("body = %s (%v)", rec.Body, err)
	}
	if strings.Contains(rec.Body.String(), "kaboom") {
		t.Fatal("panic value leaked to client")
	}
	out := logs.String()
	for _, want := range []string{`"panic recovered"`, `"panic":"kaboom"`, `"request_id":"req-123"`, `"status":500`, `"stack"`} {
		if !strings.Contains(out, want) {
			t.Errorf("logs missing %s:\n%s", want, out)
		}
	}
}

func TestPanicAfterWriteAbortsConnection(t *testing.T) {
	h := Recover(quietLogger(nil))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		panic("mid-stream")
	}))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler { //nolint:errorlint
			t.Fatalf("recovered %v, want http.ErrAbortHandler", v)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func TestErrAbortHandlerPassesThrough(t *testing.T) {
	h := Recover(quietLogger(nil))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler { //nolint:errorlint
			t.Fatalf("recovered %v", v)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func TestLoggerRecordsRequest(t *testing.T) {
	var logs bytes.Buffer
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("12345"))
	}), RequestID, Logger(quietLogger(&logs)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/messages?otp=secret", nil))

	var entry map[string]any
	if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
		t.Fatalf("log: %v (%s)", err, logs.String())
	}
	if entry["status"] != 202.0 || entry["bytes"] != 5.0 || entry["path"] != "/v1/messages" || entry["method"] != "POST" {
		t.Fatalf("entry = %v", entry)
	}
	if entry["request_id"] == "" || entry["request_id"] != rec.Header().Get(RequestIDHeader) {
		t.Fatalf("request_id %v vs header %q", entry["request_id"], rec.Header().Get(RequestIDHeader))
	}
	if strings.Contains(logs.String(), "secret") {
		t.Fatal("query string logged")
	}
}

func TestRecorderForwardsFlush(t *testing.T) {
	h := Logger(quietLogger(nil))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("Flush: %v", err)
		}
		if _, ok := w.(http.Hijacker); !ok {
			t.Error("recorder must expose http.Hijacker for WebSocket upgrades")
		}
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !rec.Flushed {
		t.Fatal("flush not forwarded")
	}
}

func TestRequestID(t *testing.T) {
	var seen string
	h := RequestID(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = RequestIDFrom(r.Context())
	}))
	tests := []struct {
		name, incoming string
		keep           bool
	}{
		{"valid propagated", "abc-123_X.y", true},
		{"missing generated", "", false},
		{"invalid replaced", "bad id\r\n", false},
		{"too long replaced", strings.Repeat("a", 65), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.incoming != "" {
				req.Header.Set(RequestIDHeader, tc.incoming)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			got := rec.Header().Get(RequestIDHeader)
			if got != seen || !validRequestID(got) {
				t.Fatalf("header %q, context %q", got, seen)
			}
			if tc.keep != (got == tc.incoming) {
				t.Fatalf("got %q for incoming %q", got, tc.incoming)
			}
		})
	}
	if RequestIDFrom(context.Background()) != "" {
		t.Fatal("empty context should have no request ID")
	}
}

func TestDefaultOriginPolicy(t *testing.T) {
	allowed := []string{
		"https://jamshedpur.tech", "https://app.jamshedpur.tech", "https://JAMSHEDPUR.tech",
		"http://localhost:5173", "https://localhost", "http://127.0.0.1:8080", "http://[::1]:3000",
	}
	denied := []string{
		"", "null", "http://jamshedpur.tech", "https://jamshedpur.tech:8443", "https://evil-jamshedpur.tech",
		"https://jamshedpur.tech.evil.com", "https://evil.com", "ftp://localhost", "https://user@jamshedpur.tech",
		"https://jamshedpur.tech/path",
	}
	for _, o := range allowed {
		if !DefaultOriginPolicy(o) {
			t.Errorf("%q should be allowed", o)
		}
	}
	for _, o := range denied {
		if DefaultOriginPolicy(o) {
			t.Errorf("%q should be denied", o)
		}
	}
}

func TestCORS(t *testing.T) {
	var reached atomic.Int32
	h := CORS(nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("allowed preflight", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/v1/messages", nil)
		req.Header.Set("Origin", "https://jamshedpur.tech")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent ||
			rec.Header().Get("Access-Control-Allow-Origin") != "https://jamshedpur.tech" ||
			!strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
			t.Fatalf("status %d headers %v", rec.Code, rec.Header())
		}
		if rec.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatal("credentials must not be allowed")
		}
	})
	t.Run("denied preflight", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/", nil)
		req.Header.Set("Origin", "https://evil.com")
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("status %d headers %v", rec.Code, rec.Header())
		}
	})
	t.Run("allowed simple request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Origin", "http://localhost:5173")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" ||
			!strings.Contains(rec.Header().Get("Access-Control-Expose-Headers"), RequestIDHeader) {
			t.Fatalf("headers %v", rec.Header())
		}
	})
	t.Run("denied simple request passes without headers", func(t *testing.T) {
		before := reached.Load()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Origin", "https://evil.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if reached.Load() != before+1 || rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("headers %v", rec.Header())
		}
		if !strings.Contains(strings.Join(rec.Header().Values("Vary"), ","), "Origin") {
			t.Fatal("missing Vary: Origin")
		}
	})
}

func TestHealth(t *testing.T) {
	var dbDown atomic.Bool
	dbDown.Store(true)
	checks := []Check{
		{Name: "postgres", Fn: func(context.Context) error {
			if dbDown.Load() {
				return errors.New("down")
			}
			return nil
		}},
		{Name: "nats", Fn: func(context.Context) error { return nil }},
		{Name: "valkey", Fn: func(context.Context) error { panic("bad check") }},
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	h := Health(checks...)(next)

	get := func(path, method string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}

	if rec := get("/healthz", http.MethodGet); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("healthz %d %s", rec.Code, rec.Body)
	}
	rec := get("/readyz", http.MethodGet)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz status %d", rec.Code)
	}
	var body struct {
		Status string   `json:"status"`
		Failed []string `json:"failed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if strings.Join(body.Failed, ",") != "postgres,valkey" || strings.Contains(rec.Body.String(), "down") {
		t.Fatalf("body = %s", rec.Body)
	}

	h = Health(checks[:2]...)(next)
	dbDown.Store(false)
	if rec := get("/readyz", http.MethodGet); rec.Code != http.StatusOK {
		t.Fatalf("readyz after recovery %d %s", rec.Code, rec.Body)
	}
	if rec := get("/readyz", http.MethodHead); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD readyz %d len %d", rec.Code, rec.Body.Len())
	}
	if rec := get("/healthz", http.MethodPost); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST healthz %d", rec.Code)
	}
	if rec := get("/v1/other", http.MethodGet); rec.Code != http.StatusTeapot {
		t.Fatalf("passthrough %d", rec.Code)
	}
}

func TestReadyzTimeout(t *testing.T) {
	h := Health(Check{Name: "slow", Fn: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}})(http.NotFoundHandler())
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil).WithContext(ctx))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
}

// serveReadyz runs /readyz in a goroutine and fails the test if it does not
// respond within limit. It returns the response and the elapsed time.
func serveReadyz(t *testing.T, ctx context.Context, h http.Handler, limit time.Duration) (*httptest.ResponseRecorder, time.Duration) {
	t.Helper()
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	start := time.Now()
	go func() {
		defer close(done)
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil).WithContext(ctx))
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("/readyz did not respond within %v", limit)
	}
	return rec, time.Since(start)
}

func assertFailed(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503; body %s", rec.Code, rec.Body)
	}
	var body struct {
		Status string   `json:"status"`
		Failed []string `json:"failed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "unavailable" || strings.Join(body.Failed, ",") != want {
		t.Fatalf("body = %s, want failed %q", rec.Body, want)
	}
}

// Regression for the cross-model review on PR #12: a check that outlives the
// deadline (here: waits for cancellation, then stays blocked before returning
// nil) must not hold /readyz open or turn into a late 200.
func TestReadyzStuckCheckReturns503BeforeRelease(t *testing.T) {
	release := make(chan struct{})
	var stuckReturned atomic.Bool
	t.Cleanup(func() { close(release) })

	h := Health(
		Check{Name: "nats", Fn: func(context.Context) error { return nil }},
		Check{Name: "stuck", Fn: func(ctx context.Context) error {
			<-ctx.Done()
			<-release
			stuckReturned.Store(true)
			return nil
		}},
		Check{Name: "ignores-ctx", Fn: func(context.Context) error {
			<-release
			return nil
		}},
	)(http.NotFoundHandler())

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	rec, _ := serveReadyz(t, ctx, h, ReadyTimeout)
	if stuckReturned.Load() {
		t.Fatal("stuck check returned before release")
	}
	assertFailed(t, rec, "stuck,ignores-ctx")
}

// A check that never honors ctx is cut off by ReadyTimeout itself.
func TestReadyzEnforcesReadyTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the full ReadyTimeout")
	}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	h := Health(Check{Name: "hung", Fn: func(context.Context) error {
		<-release
		return nil
	}})(http.NotFoundHandler())

	rec, elapsed := serveReadyz(t, context.Background(), h, ReadyTimeout+time.Second)
	if elapsed < ReadyTimeout {
		t.Fatalf("responded after %v, before ReadyTimeout %v", elapsed, ReadyTimeout)
	}
	assertFailed(t, rec, "hung")
}

// fakeClock is a manually advanced clock for deterministic limiter tests.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestMemoryRateLimiterBurstAndRefill(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	rl, err := NewMemoryRateLimiter(Limit{Burst: 3, Interval: time.Second}, clock.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	allow := func(key string) Decision {
		t.Helper()
		d, err := rl.Allow(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	// Burst: 3 immediate requests pass, the 4th is denied.
	for i, wantRemaining := range []int{2, 1, 0} {
		if d := allow("ip:1"); !d.Allowed || d.Remaining != wantRemaining {
			t.Fatalf("request %d: %+v", i+1, d)
		}
	}
	if d := allow("ip:1"); d.Allowed || d.RetryAfter != time.Second {
		t.Fatalf("over burst: %+v", d)
	}
	// Other keys have their own bucket.
	if d := allow("ip:2"); !d.Allowed {
		t.Fatalf("independent key denied: %+v", d)
	}

	// Partial refill: half a token is not enough, RetryAfter shrinks.
	clock.Advance(500 * time.Millisecond)
	if d := allow("ip:1"); d.Allowed || d.RetryAfter != 500*time.Millisecond {
		t.Fatalf("half refill: %+v", d)
	}
	clock.Advance(500 * time.Millisecond)
	if d := allow("ip:1"); !d.Allowed || d.Remaining != 0 {
		t.Fatalf("after one interval: %+v", d)
	}
	if d := allow("ip:1"); d.Allowed {
		t.Fatalf("token reused: %+v", d)
	}

	// A long idle period refills only up to Burst.
	clock.Advance(time.Hour)
	for i := range 3 {
		if d := allow("ip:1"); !d.Allowed {
			t.Fatalf("refilled request %d denied", i+1)
		}
	}
	if d := allow("ip:1"); d.Allowed {
		t.Fatal("refill exceeded burst")
	}
}

func TestMemoryRateLimiterSweepsIdleBuckets(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	rl, _ := NewMemoryRateLimiter(Limit{Burst: 2, Interval: time.Second}, clock.Now)
	for i := range 100 {
		_, _ = rl.Allow(context.Background(), "k"+strconv.Itoa(i))
	}
	clock.Advance(3 * time.Second)
	_, _ = rl.Allow(context.Background(), "fresh")
	rl.mu.Lock()
	n := len(rl.buckets)
	rl.mu.Unlock()
	if n != 1 {
		t.Fatalf("buckets after sweep = %d, want 1", n)
	}
}

func TestMemoryRateLimiterConcurrent(t *testing.T) {
	rl, _ := NewMemoryRateLimiter(Limit{Burst: 50, Interval: time.Hour}, nil)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			if d, _ := rl.Allow(context.Background(), "shared"); d.Allowed {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if allowed.Load() != 50 {
		t.Fatalf("allowed %d, want exactly burst 50", allowed.Load())
	}
}

func TestLimitValidation(t *testing.T) {
	for _, l := range []Limit{{Burst: 0, Interval: time.Second}, {Burst: 1, Interval: 0}} {
		if _, err := NewMemoryRateLimiter(l, nil); err == nil {
			t.Errorf("limit %+v accepted", l)
		}
		if _, err := NewValkeyRateLimiter(nil, "rl:", Limit{Burst: 1, Interval: time.Second}); err == nil {
			t.Error("nil valkey client accepted")
		}
	}
}

type errLimiter struct{}

func (errLimiter) Allow(context.Context, string) (Decision, error) {
	return Decision{}, errors.New("valkey down")
}

func TestRateLimitMiddleware(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	rl, _ := NewMemoryRateLimiter(Limit{Burst: 1, Interval: 90 * time.Second}, clock.Now)
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	byHeader := func(r *http.Request) string { return r.Header.Get("X-Test-Key") }

	h := RateLimit(rl, RateLimitOptions{Key: byHeader})(ok)
	call := func(h http.Handler, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/otp/request", nil)
		if key != "" {
			req.Header.Set("X-Test-Key", key)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := call(h, "a"); rec.Code != http.StatusOK {
		t.Fatalf("first %d", rec.Code)
	}
	rec := call(h, "a")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "90" {
		t.Fatalf("second %d Retry-After=%q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if !strings.Contains(rec.Body.String(), CodeRateLimited) {
		t.Fatalf("body %s", rec.Body)
	}
	if rec := call(h, ""); rec.Code != http.StatusOK {
		t.Fatalf("empty key should bypass, got %d", rec.Code)
	}

	closed := RateLimit(errLimiter{}, RateLimitOptions{Key: byHeader, Logger: quietLogger(nil)})(ok)
	if rec := call(closed, "a"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("fail-closed %d", rec.Code)
	}
	open := RateLimit(errLimiter{}, RateLimitOptions{Key: byHeader, FailOpen: true, Logger: quietLogger(nil)})(ok)
	if rec := call(open, "a"); rec.Code != http.StatusOK {
		t.Fatalf("fail-open %d", rec.Code)
	}
}

// TestValkeyRateLimiterLive runs the Lua token bucket against a real Valkey
// when JSR_TEST_VALKEY_ADDR is set (e.g. 127.0.0.1:6379).
func TestValkeyRateLimiterLive(t *testing.T) {
	addr := os.Getenv("JSR_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("JSR_TEST_VALKEY_ADDR not set")
	}
	client, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}, DisableCache: true})
	if err != nil {
		t.Fatalf("valkey: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	prefix := "rl:test:" + time.Now().Format("150405.000000") + ":"
	key := "burst"
	t.Cleanup(func() { client.Do(context.Background(), client.B().Del().Key(prefix+key).Build()) })

	rl, err := NewValkeyRateLimiter(client, prefix, Limit{Burst: 3, Interval: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	for i, wantRemaining := range []int{2, 1, 0} {
		d, err := rl.Allow(ctx, key)
		if err != nil || !d.Allowed || d.Remaining != wantRemaining {
			t.Fatalf("request %d: %+v err=%v", i+1, d, err)
		}
	}
	d, err := rl.Allow(ctx, key)
	if err != nil || d.Allowed || d.RetryAfter <= 0 || d.RetryAfter > 200*time.Millisecond {
		t.Fatalf("over burst: %+v err=%v", d, err)
	}
	time.Sleep(d.RetryAfter + 20*time.Millisecond)
	if d, err := rl.Allow(ctx, key); err != nil || !d.Allowed {
		t.Fatalf("after refill: %+v err=%v", d, err)
	}
	ttl, err := client.Do(ctx, client.B().Pttl().Key(prefix+key).Build()).AsInt64()
	if err != nil || ttl <= 0 || ttl > 1600 {
		t.Fatalf("PTTL = %d err=%v, want 0 < ttl <= 1600ms", ttl, err)
	}
}
