//go:build security

package security

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	pkgauth "github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/valkey-io/valkey-go"
)

// Environment variables that enable the end-to-end checks. All three must
// point at disposable infrastructure: the suite creates and drops its own
// databases, creates JetStream streams and deletes its own rate-limit keys.
const (
	envDatabaseURL  = "JSR_SECURITY_DATABASE_URL"  // postgres:// URL of a role allowed to CREATE DATABASE
	envNATSURL      = "JSR_SECURITY_NATS_URL"      // JetStream-enabled server
	envValkeyAddr   = "JSR_SECURITY_VALKEY_ADDR"   // host:port
	envRequireStack = "JSR_SECURITY_REQUIRE_STACK" // "1": fail instead of skipping when unset
)

const (
	modulePrefix   = "github.com/jamshedpur-tech/jsr-app/backend/services/"
	s3Bucket       = "jsr-security"
	resendTestKey  = "re_security_suite_only"
	emailFrom      = "Jamshedpur Tech <login@security.test>"
	stackStartWait = 90 * time.Second
)

// st is the running stack, or nil when the end-to-end checks are disabled.
var st *stack

// runID keeps identities, slugs and databases of concurrent or repeated runs
// apart on shared disposable infrastructure.
var runID = strconv.FormatInt(time.Now().UnixNano()%1e12, 36)

func TestMain(m *testing.M) {
	flag.Parse()
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	cfg, ok := stackConfigFromEnv()
	if !ok {
		if os.Getenv(envRequireStack) == "1" {
			fmt.Fprintf(os.Stderr, "security: %s=1 but %s, %s or %s is unset\n",
				envRequireStack, envDatabaseURL, envNATSURL, envValkeyAddr)
			return 1
		}
		fmt.Fprintln(os.Stderr, "security: end-to-end checks disabled (see README.md); running in-process checks only")
		return m.Run()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	s, err := startStack(ctx, cfg)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "security: start stack:", err)
		if s != nil {
			s.dumpLogs()
			_ = s.close()
		}
		return 1
	}
	st = s
	code := m.Run()
	if code != 0 {
		s.dumpLogs()
	}
	if err := s.close(); err != nil {
		fmt.Fprintln(os.Stderr, "security: stack shutdown:", err)
		s.dumpLogs()
		code = 1
	}
	return code
}

// needStack skips t unless the end-to-end stack is running.
func needStack(t *testing.T) *stack {
	t.Helper()
	if st == nil {
		t.Skipf("end-to-end check: set %s, %s and %s", envDatabaseURL, envNATSURL, envValkeyAddr)
	}
	return st
}

type stackConfig struct {
	adminURL, natsURL, valkeyAddr string
}

func stackConfigFromEnv() (stackConfig, bool) {
	c := stackConfig{
		adminURL:   os.Getenv(envDatabaseURL),
		natsURL:    os.Getenv(envNATSURL),
		valkeyAddr: os.Getenv(envValkeyAddr),
	}
	return c, c.adminURL != "" && c.natsURL != "" && c.valkeyAddr != ""
}

// stack is the set of real service processes under attack plus the clients
// the tests use to inspect their side effects.
type stack struct {
	dir  string
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey

	admin         *pgxpool.Pool
	dbNames       []string
	devDB, prodDB *pgxpool.Pool
	nc            *nats.Conn
	js            jetstream.JetStream
	vk            valkey.Client
	s3            *fakeS3
	resend        *fakeResend
	procs         []*proc
	closers       []func()
	coreDev       string // APP_ENV=dev core-api base URL
	coreProd      string // APP_ENV=prod core-api base URL
	gatewayWS     string // ws:// URL of gateway-ws /ws
	mediaWorker   string // media-worker base URL
	signer        *pkgauth.Signer
	verifier      *pkgauth.Verifier
}

func startStack(ctx context.Context, cfg stackConfig) (*stack, error) {
	dir, err := os.MkdirTemp("", "jsr-security-")
	if err != nil {
		return nil, err
	}
	s := &stack{dir: dir}
	if s.pub, s.priv, err = pkgauth.GenerateKeyPair(); err != nil {
		return s, err
	}
	if s.signer, err = pkgauth.NewSigner(s.priv); err != nil {
		return s, err
	}
	if s.verifier, err = pkgauth.NewVerifier(s.pub); err != nil {
		return s, err
	}

	bin, err := buildServices(ctx, dir)
	if err != nil {
		return s, err
	}

	if s.admin, err = pgxpool.New(ctx, cfg.adminURL); err != nil {
		return s, fmt.Errorf("admin database: %w", err)
	}
	devURL, err := s.createDatabase(ctx, cfg.adminURL, "dev")
	if err != nil {
		return s, err
	}
	prodURL, err := s.createDatabase(ctx, cfg.adminURL, "prod")
	if err != nil {
		return s, err
	}

	s.s3 = newFakeS3(s3Bucket)
	s3srv := newLocalServer(s.s3)
	s.closers = append(s.closers, s3srv.Close)

	s.resend, err = newFakeResend(dir, resendTestKey)
	if err != nil {
		return s, err
	}
	s.closers = append(s.closers, s.resend.Close)

	privHex := hex.EncodeToString(s.priv)
	pubHex := hex.EncodeToString(s.pub)
	common := []string{"NATS_URL=" + cfg.natsURL, "VALKEY_ADDR=" + cfg.valkeyAddr}

	devPort, err := freePort()
	if err != nil {
		return s, err
	}
	s.coreDev = "http://127.0.0.1:" + devPort
	if err := s.start(ctx, "core-api-dev", filepath.Join(bin, "core-api"), s.coreDev, append([]string{
		"APP_ENV=dev", "PORT=" + devPort, "NODE_ID=1",
		"DATABASE_URL=" + devURL, "PASETO_PRIVATE_KEY_HEX=" + privHex,
	}, common...)); err != nil {
		return s, err
	}

	// Production mode with a configured Resend key. HTTPS_PROXY and
	// SSL_CERT_FILE route the real api.resend.com call to an in-process fake
	// so the prod OTP success path runs without network egress.
	prodPort, err := freePort()
	if err != nil {
		return s, err
	}
	s.coreProd = "http://127.0.0.1:" + prodPort
	if err := s.start(ctx, "core-api-prod", filepath.Join(bin, "core-api"), s.coreProd, append([]string{
		"APP_ENV=prod", "PORT=" + prodPort, "NODE_ID=2",
		"DATABASE_URL=" + prodURL, "PASETO_PRIVATE_KEY_HEX=" + privHex,
		"RESEND_API_KEY=" + resendTestKey, "EMAIL_FROM=" + emailFrom,
		"HTTPS_PROXY=" + s.resend.ProxyURL(), "SSL_CERT_FILE=" + s.resend.CAFile(),
	}, common...)); err != nil {
		return s, err
	}

	gwPort, err := freePort()
	if err != nil {
		return s, err
	}
	s.gatewayWS = "ws://127.0.0.1:" + gwPort + "/ws"
	if err := s.start(ctx, "gateway-ws", filepath.Join(bin, "gateway-ws"), "http://127.0.0.1:"+gwPort, append([]string{
		"PORT=" + gwPort, "PASETO_PUBLIC_KEY=" + pubHex, "CORE_API_URL=" + s.coreDev,
	}, common...)); err != nil {
		return s, err
	}

	mediaPort, err := freePort()
	if err != nil {
		return s, err
	}
	s.mediaWorker = "http://127.0.0.1:" + mediaPort
	if err := s.start(ctx, "media-worker", filepath.Join(bin, "media-worker"), s.mediaWorker, []string{
		"PORT=" + mediaPort, "PASETO_PUBLIC_KEY=" + pubHex, "DATABASE_URL=" + devURL, "NATS_URL=" + cfg.natsURL,
		"R2_ENDPOINT=" + s3srv.URL, "R2_BUCKET=" + s3Bucket,
		"R2_ACCESS_KEY_ID=security-suite", "R2_SECRET_ACCESS_KEY=security-suite-not-a-secret",
		"REAPER_INTERVAL=1h",
	}); err != nil {
		return s, err
	}

	if s.devDB, err = pgxpool.New(ctx, devURL); err != nil {
		return s, err
	}
	if s.prodDB, err = pgxpool.New(ctx, prodURL); err != nil {
		return s, err
	}
	if s.nc, err = nats.Connect(cfg.natsURL); err != nil {
		return s, err
	}
	if s.js, err = jetstream.New(s.nc); err != nil {
		return s, err
	}
	if s.vk, err = valkey.NewClient(valkey.ClientOption{InitAddress: []string{cfg.valkeyAddr}, DisableCache: true}); err != nil {
		return s, err
	}
	return s, nil
}

// buildServices compiles the three attacked services from the replaced
// local modules, with the race detector when the suite itself runs with it.
func buildServices(ctx context.Context, dir string) (string, error) {
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return "", err
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		return "", err
	}
	args := []string{"build", "-trimpath", "-o", bin + string(os.PathSeparator)}
	if raceEnabled {
		args = append(args, "-race")
	}
	args = append(args,
		modulePrefix+"core-api/cmd/core-api",
		modulePrefix+"gateway-ws/cmd/gateway-ws",
		modulePrefix+"media-worker/cmd/media-worker")
	cmd := exec.CommandContext(ctx, goTool, args...)
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, out.String())
	}
	return bin, nil
}

func (s *stack) createDatabase(ctx context.Context, adminURL, suffix string) (string, error) {
	name := "jsrsec_" + runID + "_" + suffix
	if _, err := s.admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		return "", fmt.Errorf("create database %s: %w", name, err)
	}
	s.dbNames = append(s.dbNames, name)
	u, err := url.Parse(adminURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", fmt.Errorf("%s must be a postgres:// URL", envDatabaseURL)
	}
	u.Path = "/" + name
	return u.String(), nil
}

// proc is one service process. Its combined output goes to a log file.
type proc struct {
	name string
	cmd  *exec.Cmd
	log  string
	done chan struct{}
	err  error
}

func (s *stack) start(ctx context.Context, name, path, base string, env []string) error {
	logPath := filepath.Join(s.dir, name+".log")
	f, err := os.Create(logPath)
	if err != nil {
		return err
	}
	cmd := exec.Command(path)
	// A clean environment: no inherited proxies, credentials or GOFLAGS.
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + s.dir, "TMPDIR=" + os.TempDir()}, env...)
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Start(); err != nil {
		f.Close()
		return fmt.Errorf("start %s: %w", name, err)
	}
	p := &proc{name: name, cmd: cmd, log: logPath, done: make(chan struct{})}
	s.procs = append(s.procs, p)
	go func() {
		p.err = cmd.Wait()
		f.Close()
		close(p.done)
	}()
	return waitReady(ctx, p, base+"/readyz")
}

func waitReady(ctx context.Context, p *proc, readyURL string) error {
	ctx, cancel := context.WithTimeout(ctx, stackStartWait)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second}
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, readyURL, nil)
		if res, err := client.Do(req); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-p.done:
			return fmt.Errorf("%s exited before becoming ready: %v", p.name, p.err)
		case <-ctx.Done():
			return fmt.Errorf("%s not ready at %s: %w", p.name, readyURL, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// close stops every process gracefully and reports a crash, a non-zero exit
// or a data race report in any service log.
func (s *stack) close() error {
	var errs []error
	for i := len(s.procs) - 1; i >= 0; i-- {
		p := s.procs[i]
		select {
		case <-p.done:
		default:
			_ = p.cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-p.done:
			case <-time.After(20 * time.Second):
				_ = p.cmd.Process.Kill()
				<-p.done
				errs = append(errs, fmt.Errorf("%s did not stop within 20s of SIGTERM", p.name))
			}
		}
		if p.err != nil {
			errs = append(errs, fmt.Errorf("%s exited: %w", p.name, p.err))
		}
		if b, err := os.ReadFile(p.log); err == nil && bytes.Contains(b, []byte("WARNING: DATA RACE")) {
			errs = append(errs, fmt.Errorf("%s reported a data race (see log above)", p.name))
		}
	}
	if s.vk != nil {
		s.vk.Close()
	}
	if s.nc != nil {
		s.nc.Close()
	}
	for _, pool := range []*pgxpool.Pool{s.devDB, s.prodDB} {
		if pool != nil {
			pool.Close()
		}
	}
	for i := len(s.closers) - 1; i >= 0; i-- {
		s.closers[i]()
	}
	if s.admin != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		for _, name := range s.dbNames {
			if _, err := s.admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
				errs = append(errs, fmt.Errorf("drop database %s: %w", name, err))
			}
		}
		cancel()
		s.admin.Close()
	}
	if len(errs) == 0 {
		_ = os.RemoveAll(s.dir)
	}
	return errors.Join(errs...)
}

// dumpLogs prints the tail of every service log to stderr.
func (s *stack) dumpLogs() {
	for _, p := range s.procs {
		b, err := os.ReadFile(p.log)
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		if len(lines) > 80 {
			lines = lines[len(lines)-80:]
		}
		fmt.Fprintf(os.Stderr, "----- %s (%s) last %d lines -----\n%s\n", p.name, p.log, len(lines), strings.Join(lines, "\n"))
	}
}

func freePort() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	_, port, err := net.SplitHostPort(l.Addr().String())
	return port, err
}

// resetRateLimits deletes the core-api rate-limit buckets of one client IP
// so each test starts with full buckets even when the suite is re-run within
// the 30-second OTP-per-IP window. Only keys owned by the suite's loopback
// source addresses are touched.
func (s *stack) resetRateLimits(t *testing.T, ip string) {
	t.Helper()
	err := s.vk.Do(t.Context(), s.vk.B().Del().Key("rl:core:"+ip, "rl:otp-ip:"+ip).Build()).Error()
	if err != nil {
		t.Fatalf("reset rate limits for %s: %v", ip, err)
	}
}

// expireOTPRequestLimit deletes the one-per-minute OTP request bucket of
// email, standing in for waiting 60 seconds.
func (s *stack) expireOTPRequestLimit(t *testing.T, email string) {
	t.Helper()
	key := "rl:otp:" + hex.EncodeToString(pkgauth.HashToken(email))
	if err := s.vk.Do(t.Context(), s.vk.B().Del().Key(key).Build()).Error(); err != nil {
		t.Fatalf("expire OTP request limit: %v", err)
	}
}
