package natsub

import (
	"context"
	"errors"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

func TestSubjectBuilders(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{"channel", ChannelMsg(1234567890123456789), "jsr.chan.1234567890123456789.msg"},
		{"channel zero", ChannelMsg(0), "jsr.chan.0.msg"},
		{"channel max", ChannelMsg(math.MaxInt64), "jsr.chan.9223372036854775807.msg"},
		{"community", CommunityCtrl(42), "jsr.comm.42.ctrl"},
		{"user", UserDirect(7), "jsr.user.7.direct"},
		{"media verify", MediaVerify, "jsr.media.verify"},
		{"notify push", NotifyPush, "jsr.notify.push"},
		{"map delta", MapDelta, "jsr.map.jsr.delta"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Fatalf("got %q, want %q", tc.got, tc.want)
			}
		})
	}
}

// subjectMatches implements NATS token matching for '*' and '>' wildcards.
func subjectMatches(filter, subject string) bool {
	f := strings.Split(filter, ".")
	s := strings.Split(subject, ".")
	for i, tok := range f {
		if tok == ">" {
			return len(s) > i
		}
		if i >= len(s) || (tok != "*" && tok != s[i]) {
			return false
		}
	}
	return len(f) == len(s)
}

func TestEverySubjectIsCapturedByExactlyOneStream(t *testing.T) {
	subjects := []string{
		ChannelMsg(1), CommunityCtrl(2), UserDirect(3), MediaVerify, NotifyPush, MapDelta,
	}
	want := map[string]string{
		ChannelMsg(1):    StreamEvents,
		CommunityCtrl(2): StreamEvents,
		UserDirect(3):    StreamEvents,
		MediaVerify:      StreamMedia,
		NotifyPush:       StreamNotify,
		MapDelta:         StreamEvents,
	}
	for _, subj := range subjects {
		var owners []string
		for _, cfg := range StreamConfigs() {
			for _, filter := range cfg.Subjects {
				if subjectMatches(filter, subj) {
					owners = append(owners, cfg.Name)
				}
			}
		}
		if len(owners) != 1 || owners[0] != want[subj] {
			t.Errorf("subject %q captured by %v, want exactly [%s]", subj, owners, want[subj])
		}
	}
}

func TestStreamConfigs(t *testing.T) {
	byName := map[string]jetstream.StreamConfig{}
	for _, cfg := range StreamConfigs() {
		if _, dup := byName[cfg.Name]; dup {
			t.Fatalf("duplicate stream %s", cfg.Name)
		}
		byName[cfg.Name] = cfg
		if cfg.Storage != jetstream.FileStorage {
			t.Errorf("%s: storage = %v, want file", cfg.Name, cfg.Storage)
		}
		if cfg.Replicas != 1 {
			t.Errorf("%s: replicas = %d, want 1 (single node)", cfg.Name, cfg.Replicas)
		}
		if cfg.MaxBytes <= 0 {
			t.Errorf("%s: MaxBytes must be capped, got %d", cfg.Name, cfg.MaxBytes)
		}
	}

	ev, ok := byName[StreamEvents]
	if !ok {
		t.Fatal("missing JSR_EVENTS")
	}
	if ev.Retention != jetstream.LimitsPolicy || ev.MaxAge != 24*time.Hour || ev.Duplicates != 2*time.Minute {
		t.Errorf("JSR_EVENTS retention=%v maxAge=%v dup=%v", ev.Retention, ev.MaxAge, ev.Duplicates)
	}
	if got := strings.Join(ev.Subjects, ","); got != "jsr.chan.*.msg,jsr.comm.*.ctrl,jsr.user.*.direct,jsr.map.*.delta" {
		t.Errorf("JSR_EVENTS subjects = %s", got)
	}

	media, ok := byName[StreamMedia]
	if !ok {
		t.Fatal("missing JSR_MEDIA")
	}
	if media.Retention != jetstream.WorkQueuePolicy || strings.Join(media.Subjects, ",") != "jsr.media.*" {
		t.Errorf("JSR_MEDIA retention=%v subjects=%v", media.Retention, media.Subjects)
	}

	notify, ok := byName[StreamNotify]
	if !ok {
		t.Fatal("missing JSR_NOTIFY")
	}
	if notify.Retention != jetstream.LimitsPolicy || notify.MaxAge != 24*time.Hour ||
		strings.Join(notify.Subjects, ",") != "jsr.notify.*" {
		t.Errorf("JSR_NOTIFY retention=%v maxAge=%v subjects=%v", notify.Retention, notify.MaxAge, notify.Subjects)
	}

	// Mutating a returned slice must not leak into later calls.
	StreamConfigs()[0].Subjects[0] = "mutated"
	if StreamConfigs()[0].Subjects[0] == "mutated" {
		t.Fatal("StreamConfigs shares state between calls")
	}
}

// fakeJS records CreateOrUpdateStream calls. Embedding the interface keeps
// the fake small; any other method panics if called.
type fakeJS struct {
	jetstream.JetStream
	calls  []jetstream.StreamConfig
	failOn string
}

func (f *fakeJS) CreateOrUpdateStream(_ context.Context, cfg jetstream.StreamConfig) (jetstream.Stream, error) {
	f.calls = append(f.calls, cfg)
	if cfg.Name == f.failOn {
		return nil, errors.New("boom")
	}
	return nil, nil
}

func TestEnsureStreamsCreatesAll(t *testing.T) {
	js := &fakeJS{}
	for range 2 { // idempotent: repeated calls issue the same upserts
		if err := EnsureStreams(context.Background(), js); err != nil {
			t.Fatalf("EnsureStreams: %v", err)
		}
	}
	if len(js.calls) != 6 {
		t.Fatalf("got %d upserts, want 6", len(js.calls))
	}
	for i, name := range []string{StreamEvents, StreamMedia, StreamNotify} {
		if js.calls[i].Name != name || js.calls[i+3].Name != name {
			t.Errorf("call %d = %s / %s, want %s", i, js.calls[i].Name, js.calls[i+3].Name, name)
		}
	}
}

func TestEnsureStreamsReportsFailuresAndContinues(t *testing.T) {
	js := &fakeJS{failOn: StreamMedia}
	err := EnsureStreams(context.Background(), js)
	if err == nil || !strings.Contains(err.Error(), StreamMedia) {
		t.Fatalf("err = %v, want failure naming %s", err, StreamMedia)
	}
	if len(js.calls) != 3 {
		t.Fatalf("got %d upserts, want 3 (continue after failure)", len(js.calls))
	}
}

func TestEnsureStreamsNil(t *testing.T) {
	if err := EnsureStreams(context.Background(), nil); err == nil {
		t.Fatal("want error for nil JetStream")
	}
}

// TestEnsureStreamsLive runs against a real JetStream server when
// JSR_TEST_NATS_URL is set (e.g. nats://127.0.0.1:4222 from the dev compose
// stack). It verifies idempotency and the Msg-Id duplicate window.
func TestEnsureStreamsLive(t *testing.T) {
	url := os.Getenv("JSR_TEST_NATS_URL")
	if url == "" {
		t.Skip("JSR_TEST_NATS_URL not set")
	}
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("jetstream: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for i := range 2 {
		if err := EnsureStreams(ctx, js); err != nil {
			t.Fatalf("EnsureStreams #%d: %v", i+1, err)
		}
	}

	subj := ChannelMsg(time.Now().UnixNano())
	msgID := "natsub-live-" + subj
	first, err := js.Publish(ctx, subj, []byte("x"), jetstream.WithMsgID(msgID))
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	second, err := js.Publish(ctx, subj, []byte("x"), jetstream.WithMsgID(msgID))
	if err != nil {
		t.Fatalf("publish dup: %v", err)
	}
	if first.Stream != StreamEvents || !second.Duplicate {
		t.Fatalf("first=%+v second=%+v, want stream %s and duplicate", first, second, StreamEvents)
	}
}
