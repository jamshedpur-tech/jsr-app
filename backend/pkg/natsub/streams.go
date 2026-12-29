package natsub

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// JetStream stream names.
const (
	StreamEvents = "JSR_EVENTS"
	StreamMedia  = "JSR_MEDIA"
	StreamNotify = "JSR_NOTIFY"
)

// Retention and sizing shared by the stream definitions. Sizes are capped so
// a single-node OCI Always Free box can never fill its disk with JetStream
// data; DiscardOld drops the oldest messages once a cap is reached.
const (
	// EventsMaxAge bounds how far back a reconnecting gateway can replay.
	// Clients older than this fall back to HTTP delta sync.
	EventsMaxAge = 24 * time.Hour
	// MediaMaxAge bounds unprocessed verify jobs; the orphan reaper deletes
	// unconfirmed uploads after one hour anyway.
	MediaMaxAge = 24 * time.Hour
	// NotifyMaxAge bounds undelivered push requests.
	NotifyMaxAge = 24 * time.Hour
	// DuplicateWindow is the Nats-Msg-Id de-duplication window used by the
	// core-api outbox relay so re-published rows are dropped server-side.
	DuplicateWindow = 2 * time.Minute

	EventsMaxBytes = 1 << 30   // 1 GiB
	MediaMaxBytes  = 64 << 20  // 64 MiB
	NotifyMaxBytes = 256 << 20 // 256 MiB
)

// StreamConfigs returns the canonical JetStream stream definitions. A fresh
// slice is returned on every call so callers may modify it freely.
func StreamConfigs() []jetstream.StreamConfig {
	return []jetstream.StreamConfig{
		{
			Name:        StreamEvents,
			Description: "Realtime fan-out events: channel messages, community control, user direct, map deltas",
			Subjects:    []string{ChannelMsgAll, CommunityCtrlAll, UserDirectAll, MapDeltaAll},
			Retention:   jetstream.LimitsPolicy,
			Discard:     jetstream.DiscardOld,
			MaxAge:      EventsMaxAge,
			MaxBytes:    EventsMaxBytes,
			Duplicates:  DuplicateWindow,
			Storage:     jetstream.FileStorage,
			Compression: jetstream.S2Compression,
			Replicas:    1,
		},
		{
			// WorkQueue: every verify job is removed once media-worker acks it.
			Name:        StreamMedia,
			Description: "Media verification work queue for media-worker",
			Subjects:    []string{MediaAll},
			Retention:   jetstream.WorkQueuePolicy,
			Discard:     jetstream.DiscardOld,
			MaxAge:      MediaMaxAge,
			MaxBytes:    MediaMaxBytes,
			Duplicates:  DuplicateWindow,
			Storage:     jetstream.FileStorage,
			Replicas:    1,
		},
		{
			Name:        StreamNotify,
			Description: "Offline push notification requests for notify-worker",
			Subjects:    []string{NotifyAll},
			Retention:   jetstream.LimitsPolicy,
			Discard:     jetstream.DiscardOld,
			MaxAge:      NotifyMaxAge,
			MaxBytes:    NotifyMaxBytes,
			Duplicates:  DuplicateWindow,
			Storage:     jetstream.FileStorage,
			Replicas:    1,
		},
	}
}

// EnsureStreams idempotently creates or updates every stream returned by
// StreamConfigs. It is safe to call from every service on every start-up.
//
// All streams are attempted even if one fails; the returned error joins
// every failure.
func EnsureStreams(ctx context.Context, js jetstream.JetStream) error {
	if js == nil {
		return errors.New("natsub: nil JetStream context")
	}
	var errs []error
	for _, cfg := range StreamConfigs() {
		if _, err := js.CreateOrUpdateStream(ctx, cfg); err != nil {
			errs = append(errs, fmt.Errorf("natsub: ensure stream %s: %w", cfg.Name, err))
		}
	}
	return errors.Join(errs...)
}
