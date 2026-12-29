package mappins

import (
	"context"
	"log/slog"
	"time"

	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/outbox"
)

// Sweeper defaults.
const (
	SweepInterval = 60 * time.Second
	SweepBatch    = 500
	PurgeInterval = time.Hour
	PurgeBatch    = 1000
)

// Sweeper expires due pins and purges old tombstones. Each expiry batch is
// one transaction that writes at most one outbox row: a single
// MapPinDelta{removed: [...]} for the batch, excluding pins by shadowbanned
// authors. A mass expiry therefore costs one frame per socket, not hundreds.
//
// Several core-api instances may run a Sweeper: PGStore.ExpireDue takes a
// transaction-scoped advisory lock and skips locked rows.
type Sweeper struct {
	store SweepStore
	ids   IDGenerator
	wake  chan<- struct{}
	log   *slog.Logger
	now   func() time.Time

	interval      time.Duration
	batch         int
	purgeInterval time.Duration
	purgeBatch    int
	lastPurge     time.Time
}

// NewSweeper returns a Sweeper with the default interval and batch sizes.
// wake is the relay's wake channel (may be nil); logger may be nil.
func NewSweeper(store SweepStore, ids IDGenerator, wake chan<- struct{}, logger *slog.Logger) *Sweeper {
	if store == nil || ids == nil {
		panic("mappins: NewSweeper requires a store and an ID generator")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Sweeper{
		store:         store,
		ids:           ids,
		wake:          wake,
		log:           logger,
		now:           time.Now,
		interval:      SweepInterval,
		batch:         SweepBatch,
		purgeInterval: PurgeInterval,
		purgeBatch:    PurgeBatch,
	}
}

// Run sweeps immediately (clearing any backlog left by downtime), then every
// interval, until ctx is cancelled. A cancelled transaction rolls back, so
// nothing is left half-done. Run must not be called concurrently with itself.
func (s *Sweeper) Run(ctx context.Context) {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.sweep(ctx)
		s.maybePurge(ctx)
		t.Reset(s.interval)
	}
}

// sweep expires due pins in batches until a short batch comes back. It
// returns the number of pins expired.
func (s *Sweeper) sweep(ctx context.Context) int {
	total := 0
	for ctx.Err() == nil {
		n, err := s.store.ExpireDue(ctx, s.batch, s.removalRows)
		if err != nil {
			if ctx.Err() == nil {
				s.log.LogAttrs(ctx, slog.LevelError, "mappins: sweep", slog.String("error", err.Error()))
			}
			break
		}
		total += n
		if n > 0 {
			outbox.Notify(s.wake)
		}
		if n < s.batch {
			break
		}
	}
	return total
}

// removalRows builds the single outbox row for one expiry batch.
func (s *Sweeper) removalRows(rms []Removal) ([]outbox.Row, error) {
	delta := removalDelta(rms)
	if delta == nil {
		return nil, nil
	}
	return deltaRows(s.ids, delta)
}

// maybePurge deletes old tombstones once per purgeInterval.
func (s *Sweeper) maybePurge(ctx context.Context) {
	now := s.now()
	if !s.lastPurge.IsZero() && now.Sub(s.lastPurge) < s.purgeInterval {
		return
	}
	s.lastPurge = now
	for ctx.Err() == nil {
		n, err := s.store.PurgeTombstones(ctx, s.purgeBatch)
		if err != nil {
			if ctx.Err() == nil {
				s.log.LogAttrs(ctx, slog.LevelError, "mappins: purge tombstones", slog.String("error", err.Error()))
			}
			return
		}
		if n < s.purgeBatch {
			return
		}
	}
}
