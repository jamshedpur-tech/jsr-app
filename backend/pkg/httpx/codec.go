// Package httpx holds the shared HTTP plumbing for jamshedpur.tech services:
// Protobuf/JSON body codecs with Zstd response compression, middleware
// (request ID, structured logging, panic recovery, CORS, health probes) and
// token-bucket rate limiting backed by Valkey or memory.
package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Media types understood by the codec.
const (
	ContentTypeProto = "application/x-protobuf"
	ContentTypeJSON  = "application/json"

	// contentTypeProtoAlt is the newer IANA-style protobuf media type; it is
	// accepted on input and in Accept headers, but responses always use
	// ContentTypeProto.
	contentTypeProtoAlt = "application/protobuf"
	jsonWithCharset     = ContentTypeJSON + "; charset=utf-8"
)

const (
	// DefaultMaxBodyBytes applies when ReadProto is called with maxBytes <= 0.
	DefaultMaxBodyBytes int64 = 1 << 20 // 1 MiB
	// MinCompressBytes is the smallest response body WriteProto compresses.
	// Below this size the Zstd frame overhead outweighs any saving.
	MinCompressBytes = 512
)

// Error codes written by this package. Services may define their own codes;
// these cover the transport-level failures.
const (
	CodeBadRequest           = "bad_request"
	CodePayloadTooLarge      = "payload_too_large"
	CodeUnsupportedMediaType = "unsupported_media_type"
	CodeRateLimited          = "rate_limited"
	CodeInternal             = "internal"
	CodeUnavailable          = "unavailable"
	CodeForbidden            = "forbidden"
	CodeMethodNotAllowed     = "method_not_allowed"
)

// Errors returned by ReadProto; test with errors.Is. ReadErrorStatus maps
// them to an HTTP status and error code.
var (
	ErrBodyTooLarge         = errors.New("httpx: request body too large")
	ErrUnsupportedMediaType = errors.New("httpx: unsupported media type")
	ErrMalformedBody        = errors.New("httpx: malformed request body")
)

var (
	protoUnmarshal = proto.UnmarshalOptions{}
	// DiscardUnknown mirrors binary protobuf's forward compatibility: newer
	// clients may send fields this server does not know yet.
	jsonUnmarshal = protojson.UnmarshalOptions{DiscardUnknown: true}
	jsonMarshal   = protojson.MarshalOptions{}
)

// zstdEncoder is shared by all requests. EncodeAll is safe for concurrent
// use; concurrency defaults to GOMAXPROCS.
var zstdEncoder = sync.OnceValue(func() *zstd.Encoder {
	enc, err := zstd.NewWriter(nil,
		zstd.WithEncoderLevel(zstd.SpeedDefault),
		zstd.WithLowerEncoderMem(true),
	)
	if err != nil {
		panic("httpx: zstd encoder: " + err.Error()) // only on invalid options
	}
	return enc
})

// ReadProto decodes the request body into msg. Binary protobuf
// (application/x-protobuf, application/protobuf, or a missing Content-Type)
// and protojson (application/json) are accepted. Bodies larger than maxBytes
// (DefaultMaxBodyBytes when maxBytes <= 0) are rejected without being fully
// read. Compressed request bodies are not supported.
func ReadProto(r *http.Request, msg proto.Message, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	isJSON, err := requestIsJSON(r.Header.Get("Content-Type"))
	if err != nil {
		return err
	}
	if ce := strings.TrimSpace(r.Header.Get("Content-Encoding")); ce != "" && !strings.EqualFold(ce, "identity") {
		return fmt.Errorf("%w: content-encoding %q", ErrUnsupportedMediaType, ce)
	}
	if r.ContentLength > maxBytes {
		return ErrBodyTooLarge
	}

	var buf bytes.Buffer
	if r.ContentLength > 0 {
		buf.Grow(int(r.ContentLength))
	}
	if r.Body != nil {
		if _, err := buf.ReadFrom(io.LimitReader(r.Body, maxBytes+1)); err != nil {
			return fmt.Errorf("%w: read: %v", ErrMalformedBody, err)
		}
	}
	if int64(buf.Len()) > maxBytes {
		return ErrBodyTooLarge
	}

	if isJSON {
		err = jsonUnmarshal.Unmarshal(buf.Bytes(), msg)
	} else {
		err = protoUnmarshal.Unmarshal(buf.Bytes(), msg)
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMalformedBody, err)
	}
	return nil
}

// ReadErrorStatus maps an error returned by ReadProto to an HTTP status and
// error code suitable for WriteError.
func ReadErrorStatus(err error) (status int, code string) {
	switch {
	case errors.Is(err, ErrBodyTooLarge):
		return http.StatusRequestEntityTooLarge, CodePayloadTooLarge
	case errors.Is(err, ErrUnsupportedMediaType):
		return http.StatusUnsupportedMediaType, CodeUnsupportedMediaType
	default:
		return http.StatusBadRequest, CodeBadRequest
	}
}

// WriteProto writes msg with the given status.
//
// The body is binary protobuf unless the client prefers application/json in
// its Accept header; with no explicit preference (no Accept, or only */*) a
// JSON request gets a JSON response, so plain curl usage works. The body is
// Zstd-compressed when Accept-Encoding allows zstd and the body is at least
// MinCompressBytes.
//
// If msg cannot be marshalled a 500 error is written and the marshal error
// returned. Errors writing to the client are returned as-is.
func WriteProto(w http.ResponseWriter, r *http.Request, status int, msg proto.Message) error {
	asJSON := r != nil && prefersJSON(r)

	var (
		body []byte
		err  error
	)
	if asJSON {
		body, err = jsonMarshal.Marshal(msg)
	} else {
		body, err = proto.Marshal(msg)
	}
	if err != nil {
		WriteError(w, http.StatusInternalServerError, CodeInternal, "failed to encode response")
		return fmt.Errorf("httpx: marshal response: %w", err)
	}

	h := w.Header()
	if asJSON {
		h.Set("Content-Type", jsonWithCharset)
	} else {
		h.Set("Content-Type", ContentTypeProto)
	}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Add("Vary", "Accept")
	h.Add("Vary", "Accept-Encoding")
	h.Del("Content-Encoding")

	if !bodyAllowed(status) {
		h.Del("Content-Length")
		w.WriteHeader(status)
		return nil
	}

	if len(body) >= MinCompressBytes && r != nil && acceptsZstd(r) {
		body = zstdEncoder().EncodeAll(body, make([]byte, 0, len(body)/2))
		h.Set("Content-Encoding", "zstd")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r != nil && r.Method == http.MethodHead {
		return nil
	}
	_, err = w.Write(body)
	return err
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteError writes {"code": code, "message": msg} as JSON with the given
// status. Error bodies are always JSON so any client (Ktor, curl, browser)
// can read them without the protobuf schema.
func WriteError(w http.ResponseWriter, status int, code, msg string) {
	body, err := json.Marshal(errorBody{Code: code, Message: msg})
	if err != nil { // unreachable for two strings; keep a safe fallback
		body = []byte(`{"code":"internal","message":"internal error"}`)
	}
	body = append(body, '\n')

	h := w.Header()
	h.Set("Content-Type", jsonWithCharset)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Del("Content-Encoding")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// requestIsJSON reports whether a Content-Type header selects protojson.
func requestIsJSON(contentType string) (bool, error) {
	if strings.TrimSpace(contentType) == "" {
		return false, nil
	}
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false, fmt.Errorf("%w: %q", ErrUnsupportedMediaType, contentType)
	}
	switch mt {
	case ContentTypeProto, contentTypeProtoAlt:
		return false, nil
	case ContentTypeJSON:
		return true, nil
	default:
		return false, fmt.Errorf("%w: %q", ErrUnsupportedMediaType, mt)
	}
}

// prefersJSON performs Accept negotiation between protobuf and JSON. Ties go
// to protobuf, the primary wire format.
func prefersJSON(r *http.Request) bool {
	qJSON, qProto, qWild := -1.0, -1.0, -1.0
	for _, part := range headerTokens(r.Header.Values("Accept")) {
		mt, params, err := mime.ParseMediaType(part)
		if err != nil {
			continue
		}
		q := parseQ(params["q"])
		switch mt {
		case ContentTypeJSON:
			qJSON = max(qJSON, q)
		case ContentTypeProto, contentTypeProtoAlt:
			qProto = max(qProto, q)
		case "*/*", "application/*":
			qWild = max(qWild, q)
		}
	}
	if qJSON < 0 && qProto < 0 {
		isJSON, err := requestIsJSON(r.Header.Get("Content-Type"))
		return err == nil && isJSON
	}
	if qJSON < 0 {
		qJSON = qWild
	}
	if qProto < 0 {
		qProto = qWild
	}
	return qJSON > qProto
}

// acceptsZstd reports whether Accept-Encoding lists zstd with q > 0.
func acceptsZstd(r *http.Request) bool {
	for _, part := range headerTokens(r.Header.Values("Accept-Encoding")) {
		name, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "zstd") {
			continue
		}
		q := 1.0
		for p := range strings.SplitSeq(params, ";") {
			if k, v, ok := strings.Cut(strings.TrimSpace(p), "="); ok && strings.EqualFold(k, "q") {
				q = parseQ(v)
			}
		}
		return q > 0
	}
	return false
}

// headerTokens splits comma-separated header values into trimmed elements.
func headerTokens(values []string) []string {
	var out []string
	for _, v := range values {
		for part := range strings.SplitSeq(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// parseQ parses an RFC 9110 quality value; missing or invalid means 1.
func parseQ(s string) float64 {
	if s == "" {
		return 1
	}
	q, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || q < 0 || q > 1 {
		return 1
	}
	return q
}

func bodyAllowed(status int) bool {
	return status >= 200 && status != http.StatusNoContent && status != http.StatusNotModified
}
