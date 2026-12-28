package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/jamshedpur-tech/jsr-app/backend/services/notify-worker/internal/coalesce"
	"github.com/jamshedpur-tech/jsr-app/backend/services/notify-worker/internal/suppress"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeMsg records the acknowledgement outcome of one JetStream message.
type fakeMsg struct {
	jetstream.Msg
	data      []byte
	delivered uint64

	mu       sync.Mutex
	progress []time.Time
	acks     int
	naks     []time.Duration
	terms    []string
	settled  chan struct{}
}

func newMsg(t *testing.T, v any, delivered uint64) *fakeMsg {
	t.Helper()
	b, ok := v.([]byte)
	if !ok {
		var err error
		if b, err = json.Marshal(v); err != nil {
			t.Fatal(err)
		}
	}
	return &fakeMsg{data: b, delivered: delivered, settled: make(chan struct{}, 8)}
}

func (m *fakeMsg) Data() []byte { return m.data }
func (m *fakeMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{NumDelivered: m.delivered}, nil
}
func (m *fakeMsg) InProgress() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.progress = append(m.progress, time.Now())
	return nil
}
func (m *fakeMsg) Ack() error {
	m.mu.Lock()
	m.acks++
	m.mu.Unlock()
	m.settled <- struct{}{}
	return nil
}
func (m *fakeMsg) NakWithDelay(d time.Duration) error {
	m.mu.Lock()
	m.naks = append(m.naks, d)
	m.mu.Unlock()
	m.settled <- struct{}{}
	return nil
}
func (m *fakeMsg) TermWithReason(r string) error {
	m.mu.Lock()
	m.terms = append(m.terms, r)
	m.mu.Unlock()
	m.settled <- struct{}{}
	return nil
}

func (m *fakeMsg) outcome() (acks int, naks []time.Duration, terms []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.acks, slices.Clone(m.naks), slices.Clone(m.terms)
}

type stubFilter struct {
	res   suppress.Result
	err   error
	calls int
	comm  int64
	ids   []int64
}

func (f *stubFilter) Filter(_ context.Context, comm int64, ids []int64) (suppress.Result, error) {
	f.calls++
	f.comm, f.ids = comm, slices.Clone(ids)
	return f.res, f.err
}

// passFilter delivers to everyone.
type passFilter struct{}

func (passFilter) Filter(_ context.Context, _ int64, ids []int64) (suppress.Result, error) {
	return suppress.Result{Deliver: ids}, nil
}

type closedBuffer struct{ after int }

func (b *closedBuffer) Add(_ coalesce.Notification, done coalesce.DoneFunc) error {
	if b.after == 0 {
		return coalesce.ErrClosed
	}
	b.after--
	go done(nil)
	return nil
}

func push(recipients ...int64) map[string]any {
	return map[string]any{
		"kind": "mention", "message_id": 500, "channel_id": 10, "community_id": 77,
		"sender_id": 1, "sender_name": "Ravi", "body": "@all chai?", "recipient_ids": recipients,
	}
}

func TestConfig(t *testing.T) {
	c := Config()
	if c.Durable != "notify-worker-v1" || c.FilterSubject != natsub.NotifyPush ||
		c.AckWait != 30*time.Second || c.MaxDeliver != 3 || c.AckPolicy != jetstream.AckExplicitPolicy ||
		c.MaxAckPending != MaxAckPending {
		t.Fatalf("config = %+v", c)
	}
	if coalesce.DefaultWindow*4 > c.AckWait {
		t.Fatal("coalescing window must stay well below AckWait")
	}
}

func TestInvalidPayloadIsTerminated(t *testing.T) {
	f := &stubFilter{}
	p := &Processor{Filter: f, Buffer: &closedBuffer{}, Log: quiet}
	m := newMsg(t, []byte(`{"kind":"nope"}`), 1)
	p.Handle(context.Background(), m)
	acks, naks, terms := m.outcome()
	if acks != 0 || len(naks) != 0 || len(terms) != 1 || f.calls != 0 {
		t.Fatalf("acks=%d naks=%v terms=%v filter=%d", acks, naks, terms, f.calls)
	}
}

func TestAllSuppressedIsAckedImmediately(t *testing.T) {
	f := &stubFilter{res: suppress.Result{Online: 1, Muted: 1}}
	p := &Processor{Filter: f, Buffer: &closedBuffer{}, Log: quiet}
	m := newMsg(t, push(2, 3, 1), 1)
	p.Handle(context.Background(), m)
	if acks, _, _ := m.outcome(); acks != 1 {
		t.Fatalf("acks = %d", acks)
	}
	// Sender (1) is never a recipient; community is passed through.
	if f.comm != 77 || !slices.Equal(f.ids, []int64{2, 3}) {
		t.Fatalf("filter got comm=%d ids=%v", f.comm, f.ids)
	}
}

func TestFilterErrorNaksThenTerminatesOnLastDelivery(t *testing.T) {
	f := &stubFilter{err: errors.New("pg down")}
	p := &Processor{Filter: f, Buffer: &closedBuffer{}, Log: quiet, RetryDelay: time.Second}

	m := newMsg(t, push(2), 1)
	p.Handle(context.Background(), m)
	if _, naks, _ := m.outcome(); !slices.Equal(naks, []time.Duration{time.Second}) {
		t.Fatalf("naks = %v", naks)
	}

	last := newMsg(t, push(2), MaxDeliver)
	p.Handle(context.Background(), last)
	if acks, naks, terms := last.outcome(); acks != 0 || len(naks) != 0 || len(terms) != 1 {
		t.Fatalf("last delivery acks=%d naks=%v terms=%v", acks, naks, terms)
	}
}

func TestDefaultRetryDelay(t *testing.T) {
	p := &Processor{Filter: &stubFilter{err: errors.New("x")}, Buffer: &closedBuffer{}, Log: quiet}
	m := newMsg(t, push(2), 1)
	p.Handle(context.Background(), m)
	if _, naks, _ := m.outcome(); !slices.Equal(naks, []time.Duration{RetryDelay}) {
		t.Fatalf("naks = %v", naks)
	}
}

func TestBufferClosedNaks(t *testing.T) {
	// Two recipients buffered, third rejected: the message must be NAKed
	// once both buffered groups finish.
	p := &Processor{Filter: passFilter{}, Buffer: &closedBuffer{after: 2}, Log: quiet}
	m := newMsg(t, push(2, 3, 4), 1)
	p.Handle(context.Background(), m)
	<-m.settled
	if acks, naks, _ := m.outcome(); acks != 0 || len(naks) != 1 {
		t.Fatalf("acks=%d naks=%v", acks, naks)
	}
}

// TestAckAfterCoalescedFlush drives a real coalescer and checks that the
// JetStream message is acked only after its groups were flushed, and a
// burst of 8 messages becomes one push per recipient.
func TestAckAfterCoalescedFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var groups []coalesce.Group
		c := coalesce.New(func(_ context.Context, g coalesce.Group) error {
			mu.Lock()
			groups = append(groups, g)
			mu.Unlock()
			return nil
		}, coalesce.Options{})
		p := &Processor{Filter: passFilter{}, Buffer: c, Log: quiet}

		var msgs []*fakeMsg
		for i := range 8 {
			body := push(2, 3)
			body["message_id"] = 1000 + i
			body["body"] = "msg " + string(rune('a'+i))
			m := newMsg(t, body, 1)
			msgs = append(msgs, m)
			p.Handle(context.Background(), m)
			time.Sleep(1500 * time.Millisecond / 8)
		}
		synctest.Wait()
		for _, m := range msgs {
			if acks, _, _ := m.outcome(); acks != 0 {
				t.Fatal("acked before the coalesced push was sent")
			}
		}

		time.Sleep(coalesce.DefaultWindow)
		synctest.Wait()
		for i, m := range msgs {
			if acks, naks, terms := m.outcome(); acks != 1 || len(naks)+len(terms) != 0 {
				t.Fatalf("msg %d: acks=%d naks=%v terms=%v", i, acks, naks, terms)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(groups) != 2 {
			t.Fatalf("groups = %d, want one per recipient", len(groups))
		}
		for _, g := range groups {
			if g.Count != 8 || g.LatestMessageID != 1007 || g.LatestBody != "msg h" ||
				!slices.Equal(g.SenderNames, []string{"Ravi"}) || g.CommunityID != 77 || g.ChannelID != 10 {
				t.Fatalf("group = %+v", g)
			}
		}
	})
}

func TestSlowFanoutRenewsUntilAck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ids := make([]int64, 1000)
		for i := range ids {
			ids[i] = int64(i + 2)
		}
		c := coalesce.New(func(context.Context, coalesce.Group) error {
			time.Sleep(500 * time.Millisecond)
			return nil
		}, coalesce.Options{})
		p := &Processor{Filter: passFilter{}, Buffer: c, Log: quiet}
		m := newMsg(t, push(ids...), 1)
		start := time.Now()
		p.Handle(t.Context(), m)
		time.Sleep(AckWait + time.Second)
		synctest.Wait()
		if len(m.settled) != 0 {
			t.Fatal("settled before the last delivery")
		}
		time.Sleep(2 * AckWait)
		synctest.Wait()
		if acks, naks, terms := m.outcome(); acks != 1 || len(naks)+len(terms) != 0 {
			t.Fatalf("acks=%d naks=%v terms=%v", acks, naks, terms)
		}
		want := []time.Time{start.Add(10 * time.Second), start.Add(20 * time.Second), start.Add(30 * time.Second)}
		if !slices.Equal(m.progress, want) {
			t.Fatalf("progress = %v, want %v", m.progress, want)
		}
	})
}

func TestPartialFailureRetriesOnlyFailedRecipient(t *testing.T) {
	for _, failures := range []int{1, MaxDeliver} {
		synctest.Test(t, func(t *testing.T) {
			attempts := map[int64]int{}
			c := coalesce.New(func(_ context.Context, g coalesce.Group) error {
				attempts[g.UserID]++
				if g.UserID == 3 && attempts[3] <= failures {
					return errors.New("fcm 503")
				}
				return nil
			}, coalesce.Options{MaxConcurrency: 1})
			p := &Processor{Filter: passFilter{}, Buffer: c, Log: quiet}
			m := newMsg(t, push(2, 3), 1)
			p.Handle(t.Context(), m)
			time.Sleep(2 * AckWait)
			synctest.Wait()
			if attempts[2] != 1 || attempts[3] != min(failures+1, MaxDeliver) {
				t.Fatalf("attempts = %v", attempts)
			}
			acks, naks, terms := m.outcome()
			if len(naks) != 0 || acks+len(terms) != 1 || (acks == 1) != (failures < MaxDeliver) {
				t.Fatalf("acks=%d naks=%v terms=%v", acks, naks, terms)
			}
			if len(m.progress) > 1 {
				t.Fatalf("unexpected progress calls: %v", m.progress)
			}
		})
	}
}

func TestFlushFailureNaksAllContributors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := coalesce.New(func(context.Context, coalesce.Group) error {
			return errors.New("fcm 503")
		}, coalesce.Options{})
		p := &Processor{Filter: passFilter{}, Buffer: c, Log: quiet}
		a, b := newMsg(t, push(2), 1), newMsg(t, push(2), 2)
		p.Handle(context.Background(), a)
		p.Handle(context.Background(), b)
		time.Sleep(coalesce.DefaultWindow)
		synctest.Wait()
		for _, m := range []*fakeMsg{a, b} {
			if acks, naks, _ := m.outcome(); acks != 0 || len(naks) != 1 {
				t.Fatalf("acks=%d naks=%v", acks, naks)
			}
		}
	})
}

// TestDrainAcksBufferedMessages checks graceful shutdown: buffered
// notifications are flushed and their messages acked when the coalescer
// drains, without waiting for the window.
func TestDrainAcksBufferedMessages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var flushed int
		var mu sync.Mutex
		c := coalesce.New(func(context.Context, coalesce.Group) error {
			mu.Lock()
			flushed++
			mu.Unlock()
			return nil
		}, coalesce.Options{Window: time.Hour})
		p := &Processor{Filter: passFilter{}, Buffer: c, Log: quiet}
		m := newMsg(t, push(2, 3, 4), 1)
		p.Handle(context.Background(), m)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { c.Run(ctx); close(done) }()
		cancel()
		<-done
		if acks, _, _ := m.outcome(); acks != 1 || flushed != 3 {
			t.Fatalf("acks=%d flushed=%d", acks, flushed)
		}

		// After drain new messages are NAKed for redelivery.
		late := newMsg(t, push(2), 1)
		p.Handle(context.Background(), late)
		if _, naks, _ := late.outcome(); len(naks) != 1 {
			t.Fatalf("late naks = %v", naks)
		}
	})
}

// --- Runner ----------------------------------------------------------------

type fakeJS struct {
	jetstream.JetStream
	streams  []string
	consumer jetstream.ConsumerConfig
	cons     *fakeConsumer
	err      error
}

func (f *fakeJS) CreateOrUpdateStream(_ context.Context, cfg jetstream.StreamConfig) (jetstream.Stream, error) {
	f.streams = append(f.streams, cfg.Name)
	return nil, nil
}

func (f *fakeJS) CreateOrUpdateConsumer(_ context.Context, stream string, cfg jetstream.ConsumerConfig) (jetstream.Consumer, error) {
	if stream != natsub.StreamNotify {
		return nil, errors.New("wrong stream " + stream)
	}
	f.consumer = cfg
	return f.cons, f.err
}

type fakeConsumer struct {
	jetstream.Consumer
	handler chan jetstream.MessageHandler
	cc      *fakeCC
}

func (c *fakeConsumer) Consume(h jetstream.MessageHandler, _ ...jetstream.PullConsumeOpt) (jetstream.ConsumeContext, error) {
	c.handler <- h
	return c.cc, nil
}

type fakeCC struct {
	jetstream.ConsumeContext
	closed  chan struct{}
	drained chan struct{}
}

func (c *fakeCC) Drain()                  { close(c.drained); close(c.closed) }
func (c *fakeCC) Closed() <-chan struct{} { return c.closed }

func TestRunnerLifecycle(t *testing.T) {
	cc := &fakeCC{closed: make(chan struct{}), drained: make(chan struct{})}
	cons := &fakeConsumer{handler: make(chan jetstream.MessageHandler, 1), cc: cc}
	js := &fakeJS{cons: cons}
	f := &stubFilter{res: suppress.Result{}}
	r := &Runner{JS: js, Processor: &Processor{Filter: f, Buffer: &closedBuffer{}, Log: quiet}, Log: quiet}

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- r.Run(ctx) }()

	h := <-cons.handler
	for !r.Ready() {
		time.Sleep(time.Millisecond)
	}
	if !slices.Equal(js.streams, []string{natsub.StreamEvents, natsub.StreamMedia, natsub.StreamNotify}) {
		t.Fatalf("streams = %v", js.streams)
	}
	if js.consumer.Durable != DurableName {
		t.Fatalf("consumer = %+v", js.consumer)
	}

	m := newMsg(t, push(2), 1)
	h(m)
	if acks, _, _ := m.outcome(); acks != 1 || f.calls != 1 {
		t.Fatalf("handler not wired: acks=%d calls=%d", acks, f.calls)
	}

	cancel()
	if err := <-errc; err != nil {
		t.Fatalf("Run: %v", err)
	}
	select {
	case <-cc.drained:
	default:
		t.Fatal("consumer was not drained")
	}
	if r.Ready() {
		t.Fatal("still ready after shutdown")
	}
}

func TestRunnerErrors(t *testing.T) {
	if err := (&Runner{}).Run(context.Background()); err == nil {
		t.Fatal("want error for missing deps")
	}
	js := &fakeJS{err: errors.New("no consumer")}
	r := &Runner{JS: js, Processor: &Processor{}, Log: quiet}
	if err := r.Run(context.Background()); err == nil {
		t.Fatal("want consumer create error")
	}
}
