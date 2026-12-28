package suppress

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/valkey-io/valkey-go"
)

func newValkeyClient(t *testing.T, addr string) valkey.Client {
	t.Helper()
	c, err := valkey.NewClient(valkey.ClientOption{
		InitAddress:       []string{addr},
		ForceSingleClient: true,
		DisableCache:      true,
	})
	if err != nil {
		t.Fatalf("valkey client: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestPresenceKey(t *testing.T) {
	if got := PresenceKey(1234567890123456789); got != "p:1234567890123456789" {
		t.Fatalf("got %q", got)
	}
}

// TestValkeyPresencePipelinesMGET checks the exact wire commands: one MGET
// per batch of p:<id> keys, all sent in a single pipeline.
func TestValkeyPresencePipelinesMGET(t *testing.T) {
	srv := newFakeValkey(t, map[string]string{"p:2": "1", "p:5": "gw-1", "p:7": "1"})
	p := &ValkeyPresence{Client: newValkeyClient(t, srv.addr()), BatchSize: 3}

	ids := []int64{1, 2, 3, 4, 5, 6, 7}
	online, err := p.Online(context.Background(), ids)
	if err != nil {
		t.Fatalf("Online: %v", err)
	}
	if len(online) != 3 || !online[2] || !online[5] || !online[7] {
		t.Fatalf("online = %v, want {2,5,7}", online)
	}
	got := srv.mgets()
	want := [][]string{{"p:1", "p:2", "p:3"}, {"p:4", "p:5", "p:6"}, {"p:7"}}
	if len(got) != len(want) {
		t.Fatalf("MGET calls = %v, want %v", got, want)
	}
	for i := range want {
		if !slices.Equal(got[i], want[i]) {
			t.Fatalf("MGET calls = %v, want %v", got, want)
		}
	}
}

func TestValkeyPresenceDefaultBatchAndEmpty(t *testing.T) {
	srv := newFakeValkey(t, map[string]string{"p:300": "1"})
	p := &ValkeyPresence{Client: newValkeyClient(t, srv.addr())}

	if online, err := p.Online(context.Background(), nil); err != nil || len(online) != 0 {
		t.Fatalf("empty input: %v %v", online, err)
	}
	if len(srv.mgets()) != 0 {
		t.Fatal("empty input must not hit Valkey")
	}

	ids := make([]int64, 300)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	online, err := p.Online(context.Background(), ids)
	if err != nil || len(online) != 1 || !online[300] {
		t.Fatalf("online = %v, err = %v", online, err)
	}
	calls := srv.mgets()
	if len(calls) != 2 || len(calls[0]) != DefaultMGetBatch || len(calls[1]) != 300-DefaultMGetBatch {
		t.Fatalf("batch sizes = %d calls", len(calls))
	}
}

func TestValkeyPresenceErrors(t *testing.T) {
	srv := newFakeValkey(t, nil)
	p := &ValkeyPresence{Client: newValkeyClient(t, srv.addr())}

	srv.setMode(modeError)
	if _, err := p.Online(context.Background(), []int64{1}); err == nil {
		t.Fatal("want error on MGET error reply")
	}
	srv.setMode(modeShort)
	if _, err := p.Online(context.Background(), []int64{1, 2}); err == nil ||
		!strings.Contains(err.Error(), "returned 1 values for 2 keys") {
		t.Fatalf("err = %v, want length mismatch", err)
	}
}

// --- PGMutes ---------------------------------------------------------------

type fakeRows struct {
	pgx.Rows
	vals []int64
	i    int
	err  error
}

func (r *fakeRows) Next() bool { r.i++; return r.i <= len(r.vals) }
func (r *fakeRows) Err() error { return r.err }
func (r *fakeRows) Close()     {}
func (r *fakeRows) Scan(dest ...any) error {
	*(dest[0].(*int64)) = r.vals[r.i-1]
	return nil
}

type fakeQuerier struct {
	sql  string
	args []any
	rows *fakeRows
	err  error
}

func (q *fakeQuerier) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql, q.args = sql, args
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

func TestPGMutesQuery(t *testing.T) {
	q := &fakeQuerier{rows: &fakeRows{vals: []int64{3, 9}}}
	m := &PGMutes{DB: q}
	muted, err := m.Muted(context.Background(), 42, []int64{3, 4, 9})
	if err != nil {
		t.Fatalf("Muted: %v", err)
	}
	if len(muted) != 2 || !muted[3] || !muted[9] {
		t.Fatalf("muted = %v", muted)
	}
	for _, frag := range []string{"FROM memberships", "community_id = $1", "user_id = ANY($2)", "muted_until > now()"} {
		if !strings.Contains(q.sql, frag) {
			t.Errorf("query %q missing %q", q.sql, frag)
		}
	}
	if q.args[0] != int64(42) || !slices.Equal(q.args[1].([]int64), []int64{3, 4, 9}) {
		t.Fatalf("args = %v", q.args)
	}
}

func TestPGMutesSkipsDMsAndEmpty(t *testing.T) {
	q := &fakeQuerier{err: errors.New("must not be called")}
	m := &PGMutes{DB: q}
	for _, tc := range []struct {
		comm int64
		ids  []int64
	}{{0, []int64{1}}, {5, nil}} {
		if muted, err := m.Muted(context.Background(), tc.comm, tc.ids); err != nil || len(muted) != 0 {
			t.Fatalf("Muted(%d,%v) = %v, %v", tc.comm, tc.ids, muted, err)
		}
	}
}

func TestPGMutesErrors(t *testing.T) {
	boom := errors.New("boom")
	if _, err := (&PGMutes{DB: &fakeQuerier{err: boom}}).Muted(context.Background(), 1, []int64{1}); !errors.Is(err, boom) {
		t.Fatalf("query err = %v", err)
	}
	q := &fakeQuerier{rows: &fakeRows{err: boom}}
	if _, err := (&PGMutes{DB: q}).Muted(context.Background(), 1, []int64{1}); !errors.Is(err, boom) {
		t.Fatalf("rows err = %v", err)
	}
}

// --- Suppressor ------------------------------------------------------------

type stubPresence struct {
	online map[int64]bool
	err    error
	calls  int
}

func (s *stubPresence) Online(_ context.Context, _ []int64) (map[int64]bool, error) {
	s.calls++
	return s.online, s.err
}

type stubMutes struct {
	muted map[int64]bool
	err   error
	got   []int64
	comm  int64
	calls int
}

func (s *stubMutes) Muted(_ context.Context, comm int64, ids []int64) (map[int64]bool, error) {
	s.calls++
	s.comm, s.got = comm, slices.Clone(ids)
	return s.muted, s.err
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestFilterSuppressesOnlineAndMuted(t *testing.T) {
	pres := &stubPresence{online: map[int64]bool{2: true, 4: true}}
	mutes := &stubMutes{muted: map[int64]bool{3: true}}
	s := &Suppressor{Presence: pres, Mutes: mutes, Log: quiet}

	res, err := s.Filter(context.Background(), 77, []int64{1, 2, 3, 4, 5})
	if err != nil {
		t.Fatalf("Filter: %v", err)
	}
	if !slices.Equal(res.Deliver, []int64{1, 5}) || res.Online != 2 || res.Muted != 1 {
		t.Fatalf("result = %+v", res)
	}
	// Mute lookup only covers users that are still candidates.
	if mutes.comm != 77 || !slices.Equal(mutes.got, []int64{1, 3, 5}) {
		t.Fatalf("mute lookup comm=%d ids=%v", mutes.comm, mutes.got)
	}
}

func TestFilterDMSkipsMuteCheck(t *testing.T) {
	mutes := &stubMutes{err: errors.New("must not be called")}
	s := &Suppressor{Presence: &stubPresence{}, Mutes: mutes, Log: quiet}
	res, err := s.Filter(context.Background(), 0, []int64{1, 2})
	if err != nil || !slices.Equal(res.Deliver, []int64{1, 2}) || mutes.calls != 0 {
		t.Fatalf("res=%+v err=%v calls=%d", res, err, mutes.calls)
	}
}

func TestFilterAllOnlineSkipsMuteCheck(t *testing.T) {
	mutes := &stubMutes{}
	s := &Suppressor{Presence: &stubPresence{online: map[int64]bool{1: true}}, Mutes: mutes, Log: quiet}
	res, err := s.Filter(context.Background(), 9, []int64{1})
	if err != nil || len(res.Deliver) != 0 || res.Online != 1 || mutes.calls != 0 {
		t.Fatalf("res=%+v err=%v calls=%d", res, err, mutes.calls)
	}
}

func TestFilterEmpty(t *testing.T) {
	pres := &stubPresence{}
	s := &Suppressor{Presence: pres, Mutes: &stubMutes{}}
	res, err := s.Filter(context.Background(), 9, nil)
	if err != nil || len(res.Deliver) != 0 || pres.calls != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestFilterPresenceErrorFailsOpen(t *testing.T) {
	s := &Suppressor{Presence: &stubPresence{err: errors.New("valkey down")}, Mutes: &stubMutes{}}
	res, err := s.Filter(context.Background(), 9, []int64{1, 2})
	if err != nil || !slices.Equal(res.Deliver, []int64{1, 2}) {
		t.Fatalf("res=%+v err=%v, want fail-open", res, err)
	}
}

func TestFilterMuteErrorIsReturned(t *testing.T) {
	boom := errors.New("pg down")
	s := &Suppressor{Presence: &stubPresence{}, Mutes: &stubMutes{err: boom}, Log: quiet}
	if _, err := s.Filter(context.Background(), 9, []int64{1}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

// TestFilterWithFakeValkey wires the real ValkeyPresence into Suppressor.
func TestFilterWithFakeValkey(t *testing.T) {
	srv := newFakeValkey(t, map[string]string{"p:11": "1"})
	s := &Suppressor{
		Presence: &ValkeyPresence{Client: newValkeyClient(t, srv.addr())},
		Mutes:    &stubMutes{muted: map[int64]bool{12: true}},
		Log:      quiet,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := s.Filter(ctx, 1, []int64{10, 11, 12})
	if err != nil || !slices.Equal(res.Deliver, []int64{10}) || res.Online != 1 || res.Muted != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}
