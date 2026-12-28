package reaper

import (
	"context"
	"log/slog"
	"time"
)

const DefaultInterval = 10 * time.Minute

type Rows interface {
	Orphans(context.Context, string) ([]string, error)
	Resolve(context.Context, string, bool, func(string, time.Duration) (bool, error)) error
}
type Reaper struct {
	Rows   Rows
	Delete func(context.Context, string) error
}

func (r Reaper) Sweep(ctx context.Context) error {
	after := ""
	for {
		keys, err := r.Rows.Orphans(ctx, after)
		if err != nil || len(keys) == 0 {
			return err
		}
		for _, key := range keys {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			item, cancel := context.WithTimeout(ctx, 12*time.Second)
			err := r.Rows.Resolve(item, key, true, func(string, time.Duration) (bool, error) {
				return false, r.Delete(item, key)
			})
			cancel()
			if err != nil {
				slog.Warn("orphan deletion failed", "error", err)
			}
			after = key
		}
	}
}

func (r Reaper) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.Sweep(ctx); err != nil {
				slog.Error("orphan sweep failed", "error", err)
			}
		}
	}
}
