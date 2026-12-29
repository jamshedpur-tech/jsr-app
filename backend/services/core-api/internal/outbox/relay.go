// Package outbox relays rows of the transactional event_outbox table to NATS
// JetStream.
//
// Writers (internal/messages and friends) insert a serialized event into
// event_outbox in the same database transaction as the state change it
// describes, then poke the relay through its wake channel. The relay polls for
// unpublished rows in ID order, publishes each one with a Nats-Msg-Id of
// "outbox-<row id>" and marks the batch as published.
//
// Delivery is at-least-once from the relay's point of view: a crash between
// publish and the published_at update re-publishes the batch. JetStream drops
// those re-publishes server-side because the stream's duplicate window
// (natsub.DuplicateWindow) is keyed on the same Nats-Msg-Id, so subscribers
// see each row once.
//
// Ordering: rows are published in ascending ID order. When a publish fails,
// later rows for the same subject are held back until the failed row goes out,
// so per-channel event order (created, updated, deleted) is preserved. Rows
// for other subjects keep flowing.
//
// Only one relay should run per database. A second relay would publish the
// same rows twice; JetStream de-duplication hides that inside the duplicate
// window, but it wastes work.
package outbox

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nats-io/nats.go/jetstream"
)

// Defaults for Options.
const (
	DefaultPollInterval   = 50 * time.Millisecond
	DefaultBatchSize      = 200
	DefaultPublishTimeout = 2 * time.Second
	DefaultMaxBackoff     = 5 * time.Second
	// maxBatchFailures aborts a batch after this many publish errors so a
	// NATS outage costs a few timeouts per cycle instead of one per subject.
	maxBatchFailures = 3
	// markTimeout bounds the published_at update, which also runs during
	// shutdown on a context detached from the cancelled Run context.
	markTimeout = 5 * time.Second
)

// MsgIDPrefix prefixes the outbox row ID in the Nats-Msg-Id header.
const MsgIDPrefix = "outbox-"

// MsgID returns the JetStream de-duplication ID for an outbox row.
func MsgID(rowID int64) string {
	return fmt.Sprintf("%s%d", MsgIDPrefix, rowID)
}

// Row is one pending event_outbox row.
type Row struct {
	ID      int64
	Subject string
	Payload []byte
}

// Store reads pending outbox rows and marks them published.
type Store interface {
	// FetchPending returns up to limit unpublished rows in ascending ID order.
	FetchPending(ctx context.Context, limit int) ([]Row, error)
	// MarkPublished sets published_at on the given rows.
	MarkPublished(ctx context.Context, ids []int64) error
}

// Publisher is the subset of jetstream.JetStream the relay uses. A
// jetstream.JetStream value satisfies it directly.
type Publisher interface {
	Publish(ctx context.Context, subject string, payload []byte, opts ...jetstream.PublishOpt) (*jetstream.PubAck, error)
}

// Options tunes a Relay. Zero values select the defaults.
type Options struct {
	// PollInterval is the delay between polls when no wake signal arrives.
	PollInterval time.Duration
	// BatchSize is the maximum number of rows fetched per query.
	BatchSize int
	// PublishTimeout bounds each JetStream publish (waiting for the PubAck).
	PublishTimeout time.Duration
	// MaxBackoff caps the poll delay after consecutive failing cycles.
	MaxBackoff time.Duration
	// Wake is the channel writers signal after committing outbox rows. When
	// nil the relay creates one with capacity 1; get it from WakeCh.
	Wake chan struct{}
	// Logger receives publish and database errors. Nil uses slog.Default().
	Logger *slog.Logger
}

// Stats is a snapshot of the relay counters.
type Stats struct {
	// Published counts rows acknowledged by JetStream (including duplicates
	// JetStream dropped, which are already delivered).
	Published uint64
	// Errors counts failed publishes, fetches and published_at updates.
	Errors uint64
}

// Relay publishes event_outbox rows to JetStream. Create it with New and
// start it with Run.
type Relay struct {
	store Store
	pub   Publisher
	log   *slog.Logger

	interval   time.Duration
	batchSize  int
	pubTimeout time.Duration
	maxBackoff time.Duration
	wake       chan struct{}

	publishedCount atomic.Uint64
	errorCount     atomic.Uint64
	running        atomic.Bool
}

// New returns a relay reading from store and publishing through pub.
func New(store Store, pub Publisher, opts Options) *Relay {
	if store == nil || pub == nil {
		panic("outbox: New requires a store and a publisher")
	}
	r := &Relay{
		store:      store,
		pub:        pub,
		log:        opts.Logger,
		interval:   opts.PollInterval,
		batchSize:  opts.BatchSize,
		pubTimeout: opts.PublishTimeout,
		maxBackoff: opts.MaxBackoff,
		wake:       opts.Wake,
	}
	if r.log == nil {
		r.log = slog.Default()
	}
	if r.interval <= 0 {
		r.interval = DefaultPollInterval
	}
	if r.batchSize <= 0 {
		r.batchSize = DefaultBatchSize
	}
	if r.pubTimeout <= 0 {
		r.pubTimeout = DefaultPublishTimeout
	}
	if r.maxBackoff < r.interval {
		r.maxBackoff = max(DefaultMaxBackoff, r.interval)
	}
	if r.wake == nil {
		r.wake = make(chan struct{}, 1)
	}
	return r
}

// WakeCh returns the channel writers signal after commit. Send with
// Notify (or a select with a default case) so writers never block.
func (r *Relay) WakeCh() chan<- struct{} { return r.wake }

// Wake asks the relay to poll now. It never blocks.
func (r *Relay) Wake() { Notify(r.wake) }

// Notify performs a non-blocking send on a wake channel. A nil channel is
// ignored. Pending signals coalesce: with capacity 1 at most one is queued.
func Notify(ch chan<- struct{}) {
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// PublishedCount returns the number of rows published so far.
func (r *Relay) PublishedCount() uint64 { return r.publishedCount.Load() }

// ErrorCount returns the number of errors seen so far.
func (r *Relay) ErrorCount() uint64 { return r.errorCount.Load() }

// Stats returns a snapshot of the counters.
func (r *Relay) Stats() Stats {
	return Stats{Published: r.publishedCount.Load(), Errors: r.errorCount.Load()}
}

// Run polls and publishes until ctx is cancelled. Rows published before the
// cancellation are still marked as published. Run must not be called
// concurrently with itself.
func (r *Relay) Run(ctx context.Context) {
	if !r.running.CompareAndSwap(false, true) {
		panic("outbox: Relay.Run called twice")
	}
	defer r.running.Store(false)

	// Drain anything committed while the service was down before waiting.
	timer := time.NewTimer(0)
	defer timer.Stop()
	var backoff time.Duration

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-r.wake:
			if backoff > 0 {
				// Failing dependency: let the backoff timer decide, or every
				// message send would trigger another doomed cycle.
				continue
			}
		}

		if err := r.cycle(ctx); err != nil && ctx.Err() == nil {
			backoff = min(max(backoff*2, r.interval), r.maxBackoff)
			timer.Reset(backoff)
			continue
		}
		backoff = 0
		timer.Reset(r.interval)
	}
}

// cycle drains the backlog: it keeps fetching full batches until a short one
// comes back. It returns the first error that ended the cycle.
func (r *Relay) cycle(ctx context.Context) error {
	for ctx.Err() == nil {
		rows, err := r.store.FetchPending(ctx, r.batchSize)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.errorCount.Add(1)
			r.log.LogAttrs(ctx, slog.LevelError, "outbox: fetch pending rows", slog.String("error", err.Error()))
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		complete, err := r.publishBatch(ctx, rows)
		if err != nil {
			return err
		}
		if !complete || len(rows) < r.batchSize {
			return nil
		}
	}
	return ctx.Err()
}

// publishBatch publishes rows and marks the successful ones. complete is false
// when some rows were held back; err is set when the batch hit failures.
func (r *Relay) publishBatch(ctx context.Context, rows []Row) (complete bool, err error) {
	published := make([]int64, 0, len(rows))
	var (
		blocked  map[string]struct{} // subjects with a failed earlier row
		failures int
		firstErr error
	)
	for _, row := range rows {
		if ctx.Err() != nil {
			break
		}
		if _, held := blocked[row.Subject]; held {
			continue
		}
		if perr := r.publish(ctx, row); perr != nil {
			if ctx.Err() != nil {
				break // shutdown, not a publish failure
			}
			r.errorCount.Add(1)
			r.log.LogAttrs(ctx, slog.LevelError, "outbox: publish",
				slog.Int64("outbox_id", row.ID),
				slog.String("subject", row.Subject),
				slog.String("error", perr.Error()),
			)
			if firstErr == nil {
				firstErr = perr
			}
			if blocked == nil {
				blocked = make(map[string]struct{})
			}
			blocked[row.Subject] = struct{}{}
			if failures++; failures >= maxBatchFailures {
				break
			}
			continue
		}
		published = append(published, row.ID)
	}

	if len(published) > 0 {
		// Detached from ctx so a shutdown mid-batch still records what was
		// delivered; otherwise every restart would re-publish the batch.
		mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), markTimeout)
		merr := r.store.MarkPublished(mctx, published)
		cancel()
		if merr != nil {
			r.errorCount.Add(1)
			r.log.LogAttrs(ctx, slog.LevelError, "outbox: mark published",
				slog.Int("rows", len(published)), slog.String("error", merr.Error()))
			// The rows will be fetched and published again; JetStream drops
			// the duplicates by Nats-Msg-Id. Count them only once marked.
			return false, merr
		}
		r.publishedCount.Add(uint64(len(published)))
	}
	if firstErr != nil {
		return false, firstErr
	}
	return len(published) == len(rows), ctx.Err()
}

func (r *Relay) publish(ctx context.Context, row Row) error {
	pctx, cancel := context.WithTimeout(ctx, r.pubTimeout)
	defer cancel()
	_, err := r.pub.Publish(pctx, row.Subject, row.Payload, jetstream.WithMsgID(MsgID(row.ID)))
	return err
}

// ---------------------------------------------------------------------------
// PostgreSQL store

// DB is the subset of *pgxpool.Pool (or *pgx.Conn) the store uses.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PGStore implements Store on the event_outbox table.
type PGStore struct {
	db DB
}

// NewPGStore returns a Store backed by db.
func NewPGStore(db DB) *PGStore {
	if db == nil {
		panic("outbox: NewPGStore requires a DB")
	}
	return &PGStore{db: db}
}

// The partial index idx_outbox_pending (id) WHERE published_at IS NULL serves
// this query as an ordered index scan.
const fetchPendingSQL = `SELECT id, subject, payload FROM event_outbox WHERE published_at IS NULL ORDER BY id ASC LIMIT $1`

const markPublishedSQL = `UPDATE event_outbox SET published_at = now() WHERE id = ANY($1) AND published_at IS NULL`

// FetchPending implements Store.
func (s *PGStore) FetchPending(ctx context.Context, limit int) ([]Row, error) {
	rows, err := s.db.Query(ctx, fetchPendingSQL, limit)
	if err != nil {
		return nil, fmt.Errorf("outbox: query pending: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Row, error) {
		var r Row
		err := row.Scan(&r.ID, &r.Subject, &r.Payload)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("outbox: scan pending: %w", err)
	}
	return out, nil
}

// MarkPublished implements Store.
func (s *PGStore) MarkPublished(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := s.db.Exec(ctx, markPublishedSQL, ids); err != nil {
		return fmt.Errorf("outbox: mark %d rows published: %w", len(ids), err)
	}
	return nil
}
