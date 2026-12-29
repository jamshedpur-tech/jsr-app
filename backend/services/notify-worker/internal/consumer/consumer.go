// Package consumer runs the durable JetStream pull consumer that feeds push
// requests from JSR_NOTIFY (jsr.notify.push) through suppression into the
// coalescer.
//
// A JetStream message is acked only after every coalesced group it
// contributed to has been delivered, so a crash while notifications are
// buffered leads to redelivery instead of loss. Partial failures retry
// only failed recipients locally. Whole-request failures are NAKed with
// a delay. Both paths use the same MaxDeliver attempt budget.
package consumer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/jamshedpur-tech/jsr-app/backend/services/notify-worker/internal/coalesce"
	"github.com/jamshedpur-tech/jsr-app/backend/services/notify-worker/internal/event"
	"github.com/jamshedpur-tech/jsr-app/backend/services/notify-worker/internal/suppress"
)

// Consumer settings.
const (
	DurableName   = "notify-worker-v1"
	AckWait       = 30 * time.Second
	MaxDeliver    = 3
	MaxAckPending = 4096
	// PullBatch is how many messages the client buffers per pull.
	PullBatch = 256
	// RetryDelay is the NAK delay before a failed message is redelivered.
	RetryDelay = 5 * time.Second
	// HandleTimeout bounds suppression lookups for one message.
	HandleTimeout = 10 * time.Second
	// DrainTimeout bounds processing of already-buffered messages on
	// shutdown.
	DrainTimeout = 15 * time.Second
)

// Config returns the durable pull consumer definition.
func Config() jetstream.ConsumerConfig {
	return jetstream.ConsumerConfig{
		Durable:       DurableName,
		Description:   "notify-worker: offline push delivery",
		FilterSubject: natsub.NotifyPush,
		DeliverPolicy: jetstream.DeliverAllPolicy,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       AckWait,
		MaxDeliver:    MaxDeliver,
		MaxAckPending: MaxAckPending,
	}
}

// Filter drops recipients that must not get a push.
type Filter interface {
	Filter(ctx context.Context, communityID int64, userIDs []int64) (suppress.Result, error)
}

// Buffer accepts notifications for coalescing.
type Buffer interface {
	Add(n coalesce.Notification, done coalesce.DoneFunc) error
}

// Processor handles one JetStream message at a time.
type Processor struct {
	Filter Filter
	Buffer Buffer
	Log    *slog.Logger

	// Zero values select RetryDelay, HandleTimeout and MaxDeliver.
	RetryDelay    time.Duration
	HandleTimeout time.Duration
	MaxDeliver    int
}

// Handle decodes msg, suppresses online and muted recipients, and buffers
// one notification per remaining recipient. It never blocks on delivery.
func (p *Processor) Handle(ctx context.Context, msg jetstream.Msg) {
	log := p.logger()
	push, err := event.Decode(msg.Data())
	if err != nil {
		log.ErrorContext(ctx, "dropping invalid push request", "err", err)
		if terr := msg.TermWithReason("invalid payload"); terr != nil {
			log.WarnContext(ctx, "term failed", "err", terr)
		}
		return
	}

	timeout := p.HandleTimeout
	if timeout <= 0 {
		timeout = HandleTimeout
	}
	fctx, cancel := context.WithTimeout(ctx, timeout)
	res, err := p.Filter.Filter(fctx, push.CommunityID, push.RecipientIDs)
	cancel()
	if err != nil {
		p.retry(ctx, msg, push, err, 0)
		return
	}
	log.DebugContext(ctx, "push request filtered",
		"message_id", push.MessageID, "recipients", len(push.RecipientIDs),
		"deliver", len(res.Deliver), "online", res.Online, "muted", res.Muted)
	if len(res.Deliver) == 0 {
		p.ack(ctx, msg)
		return
	}

	l := &latch{p: p, msg: msg, push: push, remaining: len(res.Deliver)}
	l.mu.Lock()
	l.timer = time.AfterFunc(AckWait/3, l.renew)
	l.mu.Unlock()
	l.dispatch(res.Deliver)
}

// One timer per pending message covers the coalescing window, time waiting
// for a delivery slot, and any local retries.
type latch struct {
	p    *Processor
	msg  jetstream.Msg
	push event.Push

	mu        sync.Mutex
	timer     *time.Timer
	remaining int
	failed    []int64
	retries   int
	bufferErr error
	cause     error
	succeeded bool
}

func (l *latch) renew() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.timer == nil {
		return
	}
	if err := l.msg.InProgress(); err != nil {
		l.p.logger().Warn("push progress failed", "message_id", l.push.MessageID, "err", err)
	}
	l.timer.Reset(AckWait / 3)
}

func (l *latch) dispatch(ids []int64) {
	push := l.push
	for i, uid := range ids {
		n := coalesce.Notification{
			Kind:        push.Kind,
			UserID:      uid,
			ChannelID:   push.ChannelID,
			CommunityID: push.CommunityID,
			MessageID:   push.MessageID,
			SenderName:  push.SenderName,
			Body:        push.Body,
		}
		if err := l.p.Buffer.Add(n, func(err error) { l.done(uid, 1, err) }); err != nil {
			// No callbacks will arrive for the remaining recipients.
			l.done(0, len(ids)-i, err)
			return
		}
	}
}

func (l *latch) done(uid int64, count int, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Recipient IDs are positive. Zero marks a rejected buffer suffix.
	if uid == 0 {
		l.bufferErr = err
	} else if err != nil {
		l.failed = append(l.failed, uid)
		l.cause = err
	} else {
		l.succeeded = true
	}
	l.remaining -= count
	if l.remaining != 0 {
		return
	}

	ctx := context.Background()
	if l.bufferErr == nil && l.succeeded && len(l.failed) > 0 {
		// A NAK would replay successful pushes. Keep the original pending
		// and spend its remaining delivery attempts on the failed subset.
		if deliveries(l.msg)+l.retries < l.p.maxDeliver() {
			ids := l.failed
			l.failed = nil
			l.remaining = len(ids)
			l.retries++
			time.AfterFunc(l.p.retryDelay(), func() { l.dispatch(ids) })
			return
		}
	}
	l.timer.Stop()
	l.timer = nil
	switch {
	case l.bufferErr != nil:
		l.p.retry(ctx, l.msg, l.push, l.bufferErr, 0)
	case len(l.failed) > 0:
		l.p.retry(ctx, l.msg, l.push, l.cause, l.retries)
	default:
		l.p.ack(ctx, l.msg)
	}
}

func (p *Processor) ack(ctx context.Context, msg jetstream.Msg) {
	if err := msg.Ack(); err != nil {
		p.logger().WarnContext(ctx, "ack failed", "err", err)
	}
}

func (p *Processor) maxDeliver() int {
	if p.MaxDeliver > 0 {
		return p.MaxDeliver
	}
	return MaxDeliver
}

func (p *Processor) retryDelay() time.Duration {
	if p.RetryDelay > 0 {
		return p.RetryDelay
	}
	return RetryDelay
}

func deliveries(msg jetstream.Msg) int {
	if md, err := msg.Metadata(); err == nil {
		return int(md.NumDelivered)
	}
	return 1
}

// retry NAKs msg with a delay, or terminates it on its final attempt.
func (p *Processor) retry(ctx context.Context, msg jetstream.Msg, push event.Push, cause error, retries int) {
	log := p.logger()
	delivered := deliveries(msg) + retries
	if delivered >= p.maxDeliver() {
		log.ErrorContext(ctx, "giving up on push request",
			"message_id", push.MessageID, "deliveries", delivered, "err", cause)
		if err := msg.TermWithReason("max deliveries reached"); err != nil {
			log.WarnContext(ctx, "term failed", "err", err)
		}
		return
	}
	delay := p.retryDelay()
	log.WarnContext(ctx, "push request failed; will retry",
		"message_id", push.MessageID, "deliveries", delivered, "retry_in", delay, "err", cause)
	if err := msg.NakWithDelay(delay); err != nil {
		log.WarnContext(ctx, "nak failed", "err", err)
	}
}

func (p *Processor) logger() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// Runner owns the JetStream consumer lifecycle.
type Runner struct {
	JS        jetstream.JetStream
	Processor *Processor
	Log       *slog.Logger

	ready atomic.Bool
}

// Ready reports whether the consumer is attached and pulling.
func (r *Runner) Ready() bool { return r.ready.Load() }

// Run ensures the streams and the durable consumer exist, then consumes
// until ctx is cancelled. On cancellation it drains: messages already
// pulled are still handed to the Processor (with a non-cancelled context)
// so they reach the coalescer before it is flushed.
func (r *Runner) Run(ctx context.Context) error {
	if r.JS == nil || r.Processor == nil {
		return errors.New("consumer: JS and Processor are required")
	}
	log := r.Log
	if log == nil {
		log = slog.Default()
	}
	if err := natsub.EnsureStreams(ctx, r.JS); err != nil {
		return err
	}
	cons, err := r.JS.CreateOrUpdateConsumer(ctx, natsub.StreamNotify, Config())
	if err != nil {
		return fmt.Errorf("consumer: create %s: %w", DurableName, err)
	}

	handleCtx := context.WithoutCancel(ctx)
	cc, err := cons.Consume(
		func(m jetstream.Msg) { r.Processor.Handle(handleCtx, m) },
		jetstream.PullMaxMessages(PullBatch),
		jetstream.ConsumeErrHandler(func(_ jetstream.ConsumeContext, err error) {
			log.Warn("jetstream consume error", "err", err)
		}),
	)
	if err != nil {
		return fmt.Errorf("consumer: consume: %w", err)
	}
	r.ready.Store(true)
	log.Info("consuming push requests", "stream", natsub.StreamNotify, "durable", DurableName)

	<-ctx.Done()
	r.ready.Store(false)
	cc.Drain()
	select {
	case <-cc.Closed():
	case <-time.After(DrainTimeout):
		log.Warn("consumer drain timed out; unacked messages will be redelivered")
		cc.Stop()
	}
	return nil
}
