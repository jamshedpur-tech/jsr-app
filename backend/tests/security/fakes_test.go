//go:build security

package security

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

func newLocalServer(h http.Handler) *httptest.Server { return httptest.NewServer(h) }

// fakeS3 is a path-style S3 endpoint holding objects in memory. It honours
// the If-None-Match: * create-only PUT and byte Range GETs that media-worker
// relies on, and records deletions. Signatures are not checked.
type fakeS3 struct {
	bucket  string
	mu      sync.Mutex
	objects map[string][]byte
	deleted map[string]bool
}

func newFakeS3(bucket string) *fakeS3 {
	return &fakeS3{bucket: bucket, objects: map[string][]byte{}, deleted: map[string]bool{}}
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutPrefix(r.URL.Path, "/"+f.bucket+"/")
	if !ok || key == "" {
		http.Error(w, "NoSuchBucket", http.StatusNotFound)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		if r.Header.Get("If-None-Match") != "*" {
			http.Error(w, "If-None-Match required", http.StatusBadRequest)
			return
		}
		if _, exists := f.objects[key]; exists {
			http.Error(w, "PreconditionFailed", http.StatusPreconditionFailed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.objects[key] = body
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		obj, exists := f.objects[key]
		if !exists {
			http.Error(w, "NoSuchKey", http.StatusNotFound)
			return
		}
		start, end := 0, len(obj)-1
		if rng, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok {
			a, b, _ := strings.Cut(rng, "-")
			start, _ = strconv.Atoi(a)
			if n, err := strconv.Atoi(b); err == nil && n < end {
				end = n
			}
		}
		if start > end {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(obj)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(obj[start : end+1])
	case http.MethodDelete:
		delete(f.objects, key)
		f.deleted[key] = true
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// state reports whether key is stored and whether it was ever deleted.
func (f *fakeS3) state(key string) (stored, deleted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, stored = f.objects[key]
	return stored, f.deleted[key]
}

// fakeResend impersonates https://api.resend.com for the APP_ENV=prod
// core-api. core-api reaches it through an HTTP CONNECT proxy (HTTPS_PROXY)
// and trusts it through a private CA (SSL_CERT_FILE). The proxy refuses every
// other destination and records it, so the suite also notices unexpected
// egress from the prod process.
type fakeResend struct {
	apiKey string
	tls    *httptest.Server
	proxy  *httptest.Server
	caFile string

	mu      sync.Mutex
	codes   map[string]string // recipient -> last OTP code mailed
	refused []string          // CONNECT targets other than api.resend.com:443
}

var otpInMail = regexp.MustCompile(`\b(\d{6})\b`)

func newFakeResend(dir, apiKey string) (*fakeResend, error) {
	caCert, caKey, err := newCA()
	if err != nil {
		return nil, err
	}
	leaf, err := newLeaf(caCert, caKey, "api.resend.com")
	if err != nil {
		return nil, err
	}
	caFile := filepath.Join(dir, "resend-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw}), 0o600); err != nil {
		return nil, err
	}
	f := &fakeResend{apiKey: apiKey, caFile: caFile, codes: map[string]string{}}
	f.tls = httptest.NewUnstartedServer(http.HandlerFunc(f.serveEmail))
	f.tls.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}, MinVersion: tls.VersionTLS12}
	f.tls.StartTLS()
	f.proxy = httptest.NewServer(http.HandlerFunc(f.serveConnect))
	return f, nil
}

func (f *fakeResend) ProxyURL() string { return f.proxy.URL }
func (f *fakeResend) CAFile() string   { return f.caFile }

func (f *fakeResend) Close() {
	f.proxy.CloseClientConnections()
	f.proxy.Close()
	f.tls.CloseClientConnections()
	f.tls.Close()
}

func (f *fakeResend) serveConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect || r.Host != "api.resend.com:443" {
		f.mu.Lock()
		f.refused = append(f.refused, r.Method+" "+r.Host)
		f.mu.Unlock()
		http.Error(w, "destination not allowed", http.StatusForbidden)
		return
	}
	upstream, err := net.Dial("tcp", f.tls.Listener.Addr().String())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		upstream.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go func() {
		defer upstream.Close()
		_, _ = io.Copy(upstream, buf)
	}()
	go func() {
		defer client.Close()
		_, _ = io.Copy(client, upstream)
	}()
}

func (f *fakeResend) serveEmail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/emails" {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.apiKey {
		http.Error(w, `{"message":"invalid api key"}`, http.StatusUnauthorized)
		return
	}
	var mail struct {
		From string   `json:"from"`
		To   []string `json:"to"`
		Text string   `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&mail); err != nil || len(mail.To) != 1 {
		http.Error(w, `{"message":"bad request"}`, http.StatusUnprocessableEntity)
		return
	}
	m := otpInMail.FindStringSubmatch(mail.Text)
	if m == nil {
		http.Error(w, `{"message":"no code"}`, http.StatusUnprocessableEntity)
		return
	}
	f.mu.Lock()
	f.codes[mail.To[0]] = m[1]
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"id":"security-suite"}`))
}

// code returns the OTP last mailed to email.
func (f *fakeResend) code(email string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.codes[email]
	return c, ok
}

func (f *fakeResend) refusedDestinations() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.refused...)
}

func newCA() (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "jsr security suite CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return cert, key, err
}

func newLeaf(ca *x509.Certificate, caKey *ecdsa.PrivateKey, host string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
