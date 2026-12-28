package reaper

import (
	"context"
	"errors"
	"testing"
	"time"
)

type pending map[string]bool

func (p pending) Orphans(_ context.Context, after string) ([]string, error) {
	if after == "" {
		return []string{"failed", "gone", "verified"}, nil
	}
	if after == "verified" {
		return []string{"z"}, nil
	}
	return nil, nil
}
func (p pending) Resolve(_ context.Context, key string, stale bool, fn func(string, time.Duration) (bool, error)) error {
	if !stale {
		panic("missing stale predicate")
	}
	if !p[key] {
		return nil
	}
	valid, err := fn("image/webp", 2*time.Hour)
	if !valid && err == nil {
		delete(p, key)
	}
	return err
}
func TestSweep(t *testing.T) {
	p := pending{"failed": true, "gone": true, "z": true}
	r := Reaper{p, func(_ context.Context, key string) error {
		switch key {
		case "failed":
			return errors.New("unavailable")
		case "verified":
			t.Fatal("deleted verified object")
		}
		return nil
	}}
	if err := r.Sweep(t.Context()); err != nil || len(p) != 1 || !p["failed"] {
		t.Fatal(err, p)
	}
}
