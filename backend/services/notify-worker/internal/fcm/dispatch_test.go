package fcm

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeDB emulates device_tokens for PGTokenStore.
type fakeDB struct {
	mu       sync.Mutex
	rows     [][2]string // device_id, push_token
	queryErr error
	rowsErr  error
	execErr  error
	queries  []call
	execs    []call
}

type call struct {
	sql  string
	args []any
}

func (db *fakeDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.queries = append(db.queries, call{sql, args})
	if db.queryErr != nil {
		return nil, db.queryErr
	}
	return &fakeRows{rows: slices.Clone(db.rows), err: db.rowsErr}, nil
}

func (db *fakeDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.execs = append(db.execs, call{sql, args})
	if db.execErr != nil {
		return pgconn.CommandTag{}, db.execErr
	}
	// Apply the DELETE so later reads see the token gone.
	db.rows = slices.DeleteFunc(db.rows, func(r [2]string) bool { return r[0] == args[1] && r[1] == args[2] })
	return pgconn.NewCommandTag("DELETE 1"), nil
}

type fakeRows struct {
	pgx.Rows
	rows [][2]string
	i    int
	err  error
}

func (r *fakeRows) Next() bool { r.i++; return r.i <= len(r.rows) }
func (r *fakeRows) Err() error { return r.err }
func (r *fakeRows) Close()     {}
func (r *fakeRows) Scan(dest ...any) error {
	*(dest[0].(*string)) = r.rows[r.i-1][0]
	*(dest[1].(*string)) = r.rows[r.i-1][1]
	return nil
}

func TestPGTokenStoreDevices(t *testing.T) {
	db := &fakeDB{rows: [][2]string{{"pixel", "tok-1"}, {"oppo", "tok-2"}}}
	s := &PGTokenStore{DB: db}
	devs, err := s.Devices(context.Background(), 42)
	if err != nil {
		t.Fatal(err)
	}
	want := []Device{{42, "pixel", "tok-1"}, {42, "oppo", "tok-2"}}
	if !slices.Equal(devs, want) {
		t.Fatalf("devices = %v", devs)
	}
	q := db.queries[0]
	for _, frag := range []string{"FROM device_tokens", "user_id = $1", "platform = $2", "LIMIT $3"} {
		if !strings.Contains(q.sql, frag) {
			t.Errorf("query missing %q: %s", frag, q.sql)
		}
	}
	if q.args[0] != int64(42) || q.args[1] != PlatformAndroidFCM || q.args[2] != MaxDevicesPerUser {
		t.Fatalf("args = %v", q.args)
	}
}

func TestPGTokenStoreErrors(t *testing.T) {
	boom := errors.New("boom")
	if _, err := (&PGTokenStore{DB: &fakeDB{queryErr: boom}}).Devices(context.Background(), 1); !errors.Is(err, boom) {
		t.Fatalf("query err = %v", err)
	}
	if _, err := (&PGTokenStore{DB: &fakeDB{rowsErr: boom}}).Devices(context.Background(), 1); !errors.Is(err, boom) {
		t.Fatalf("rows err = %v", err)
	}
	if err := (&PGTokenStore{DB: &fakeDB{execErr: boom}}).Delete(context.Background(), Device{}); !errors.Is(err, boom) {
		t.Fatalf("exec err = %v", err)
	}
}

func TestPGTokenStoreDeleteMatchesToken(t *testing.T) {
	db := &fakeDB{}
	if err := (&PGTokenStore{DB: db}).Delete(context.Background(), Device{7, "pixel", "tok-old"}); err != nil {
		t.Fatal(err)
	}
	e := db.execs[0]
	if !strings.HasPrefix(e.sql, "DELETE FROM device_tokens") || !strings.Contains(e.sql, "push_token = $3") {
		t.Fatalf("sql = %s", e.sql)
	}
	if e.args[0] != int64(7) || e.args[1] != "pixel" || e.args[2] != "tok-old" {
		t.Fatalf("args = %v", e.args)
	}
}

// scriptedSender returns a fixed error per token.
type scriptedSender struct {
	mu   sync.Mutex
	errs map[string]error
	sent []Message
}

func (s *scriptedSender) Send(_ context.Context, m Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, m)
	return s.errs[m.Token]
}

type memStore struct {
	devs      []Device
	deleted   []Device
	err       error
	deleteErr error
}

func (m *memStore) Devices(context.Context, int64) ([]Device, error) { return m.devs, m.err }
func (m *memStore) Delete(_ context.Context, d Device) error {
	m.deleted = append(m.deleted, d)
	return m.deleteErr
}

func TestDispatcherClassifiesResults(t *testing.T) {
	transient := &Error{HTTPStatus: 503, Retryable: true}
	store := &memStore{devs: []Device{{1, "a", "ok"}, {1, "b", "stale"}, {1, "c", "flaky"}, {1, "d", "bad"}}}
	sender := &scriptedSender{errs: map[string]error{
		"stale": &Error{HTTPStatus: 404, ErrorCode: "UNREGISTERED"},
		"flaky": transient,
		"bad":   &Error{HTTPStatus: 400, Status: "INVALID_ARGUMENT"},
	}}
	d := &Dispatcher{Tokens: store, Sender: sender, Log: quiet}
	data := map[string]string{"count": "2"}
	res, err := d.Deliver(context.Background(), 1, data, "c9")
	if res != (Result{Sent: 1, Stale: 1, Failed: 2}) {
		t.Fatalf("result = %+v", res)
	}
	if !errors.Is(err, ErrRetryable) || !errors.Is(err, transient) {
		t.Fatalf("err = %v, want only the retryable failure", err)
	}
	if len(store.deleted) != 1 || store.deleted[0].Token != "stale" {
		t.Fatalf("deleted = %v", store.deleted)
	}
	for _, m := range sender.sent {
		if m.CollapseKey != "c9" || m.Data["count"] != "2" {
			t.Fatalf("message = %+v", m)
		}
	}
}

func TestDispatcherPermanentFailuresAreNotRetried(t *testing.T) {
	store := &memStore{devs: []Device{{1, "d", "bad"}}}
	sender := &scriptedSender{errs: map[string]error{"bad": errors.New("weird")}}
	res, err := (&Dispatcher{Tokens: store, Sender: sender}).Deliver(context.Background(), 1, nil, "")
	if err != nil || res.Failed != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestDispatcherTokenLookupErrorIsRetryable(t *testing.T) {
	boom := errors.New("pg down")
	_, err := (&Dispatcher{Tokens: &memStore{err: boom}, Sender: &scriptedSender{}, Log: quiet}).
		Deliver(context.Background(), 1, nil, "")
	if !errors.Is(err, ErrRetryable) || !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestDispatcherDeleteFailureIsLoggedNotReturned(t *testing.T) {
	store := &memStore{devs: []Device{{1, "b", "stale"}}, deleteErr: errors.New("pg down")}
	sender := &scriptedSender{errs: map[string]error{"stale": &Error{HTTPStatus: 404, ErrorCode: "UNREGISTERED"}}}
	res, err := (&Dispatcher{Tokens: store, Sender: sender, Log: quiet}).Deliver(context.Background(), 1, nil, "")
	if err != nil || res.Stale != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestDispatcherNoDevices(t *testing.T) {
	sender := &scriptedSender{}
	res, err := (&Dispatcher{Tokens: &memStore{}, Sender: sender, Log: quiet}).Deliver(context.Background(), 1, nil, "")
	if err != nil || res != (Result{}) || len(sender.sent) != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

// TestStaleTokenCleanupEndToEnd runs the real HTTPSender against a fake FCM
// that reports one token UNREGISTERED, with PGTokenStore over a fake
// device_tokens table, and checks only that row is deleted.
func TestStaleTokenCleanupEndToEnd(t *testing.T) {
	g := newFakeGoogle(t)
	g.setRespond(func(tok string, _ int) (int, string) {
		if tok == "tok-stale" {
			return 404, `{"error":{"code":404,"message":"Requested entity was not found.","status":"NOT_FOUND",
				"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`
		}
		return 200, `{"name":"projects/jsr-prod/messages/0:1"}`
	})
	db := &fakeDB{rows: [][2]string{{"oppo-f9", "tok-live"}, {"old-phone", "tok-stale"}}}
	d := &Dispatcher{Tokens: &PGTokenStore{DB: db}, Sender: g.sender(t), Log: quiet}

	res, err := d.Deliver(context.Background(), 99, map[string]string{"type": "dm"}, "c1")
	if err != nil || res != (Result{Sent: 1, Stale: 1}) {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(db.execs) != 1 {
		t.Fatalf("execs = %v", db.execs)
	}
	if a := db.execs[0].args; a[0] != int64(99) || a[1] != "old-phone" || a[2] != "tok-stale" {
		t.Fatalf("delete args = %v", a)
	}
	if len(db.rows) != 1 || db.rows[0][1] != "tok-live" {
		t.Fatalf("remaining rows = %v", db.rows)
	}
}
