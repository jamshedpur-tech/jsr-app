package hub

import (
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

func subscribeMapFrame(region string) *pb.ClientFrame {
	return &pb.ClientFrame{Payload: &pb.ClientFrame_SubscribeMap{SubscribeMap: &pb.SubscribeMapRequest{Region: region}}}
}

func unsubscribeMapFrame(region string) *pb.ClientFrame {
	return &pb.ClientFrame{Payload: &pb.ClientFrame_UnsubscribeMap{UnsubscribeMap: &pb.UnsubscribeMapRequest{Region: region}}}
}

func sendFrame(t *testing.T, s *fakeSocket, f *pb.ClientFrame) {
	t.Helper()
	s.in <- marshal(t, f)
	synctest.Wait()
}

func TestMapFanoutAfterChannelRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, token := fixture(t)
		chat := login(t, h, token)
		radar := login(t, h, token)
		var deliver nats.MsgHandler
		var created, removed int
		h.subscribe = func(subject string, fn nats.MsgHandler) (func() error, error) {
			if subject != natsub.MapDelta {
				t.Errorf("unexpected subject %q", subject)
			}
			created++
			deliver = fn
			return func() error { removed++; return nil }, nil
		}

		sendFrame(t, chat, unsubscribeMapFrame(""))
		sendFrame(t, radar, subscribeMapFrame(""))
		sendFrame(t, radar, subscribeMapFrame("jsr"))
		refresh := &pb.ClientFrame{Payload: &pb.ClientFrame_Subscribe{Subscribe: &pb.SubscribeChannelsRequest{}}}
		sendFrame(t, radar, refresh)
		sendFrame(t, chat, refresh)
		if created != 1 || removed != 0 {
			t.Fatalf("map subscriptions created=%d removed=%d", created, removed)
		}

		delta := &pb.MapPinDelta{Upserted: []*pb.MapPin{{Id: 42, Version: 1}}}
		frame := &pb.ServerFrame{Payload: &pb.ServerFrame_MapDelta{MapDelta: delta}}
		msg := &nats.Msg{Subject: natsub.MapDelta, Data: encode(frame)}
		deliver(msg)
		synctest.Wait()
		if len(chat.out) != 1 || len(radar.out) != 2 || !proto.Equal(radar.out[1], frame) {
			t.Fatalf("unexpected fanout: chat=%v radar=%v", chat.out, radar.out)
		}

		sendFrame(t, radar, unsubscribeMapFrame("jsr"))
		sendFrame(t, radar, unsubscribeMapFrame(""))
		deliver(msg) // A callback queued before unsubscribe must have no recipients.
		synctest.Wait()
		if removed != 1 || len(h.topics) != 1 || h.topics[natsub.MapDelta] != nil || len(radar.out) != 2 {
			t.Fatalf("after unsubscribe: removed=%d topics=%v frames=%v", removed, h.topics, radar.out)
		}
	})
}

func TestMapInvalidRegion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, token := fixture(t)
		s := login(t, h, token)
		for i, f := range []*pb.ClientFrame{subscribeMapFrame("*"), unsubscribeMapFrame("JSR")} {
			f.Seq = uint32(i + 1)
			sendFrame(t, s, f)
			if len(s.out) != i+2 || len(h.topics) != 1 {
				t.Fatalf("topics=%v frames=%v", h.topics, s.out)
			}
			e := s.out[i+1].GetError()
			if e.GetCode() != pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT || e.GetMessage() != "Bad Request" || e.GetRefSeq() != f.Seq {
				t.Fatalf("expected 400 for seq %d, got %v", f.Seq, e)
			}
		}
	})
}

func TestMapDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, token := fixture(t)
		a, b := login(t, h, token), login(t, h, token)
		var created, removed int
		h.subscribe = func(subject string, fn nats.MsgHandler) (func() error, error) {
			created++
			return func() error { removed++; return nil }, nil
		}
		sendFrame(t, a, subscribeMapFrame("jsr"))
		sendFrame(t, b, subscribeMapFrame(""))
		members := func() int {
			h.mu.RLock()
			defer h.mu.RUnlock()
			if topic := h.topics[natsub.MapDelta]; topic != nil {
				return len(topic.members)
			}
			return 0
		}
		if created != 1 || members() != 2 {
			t.Fatal("expected two members sharing one map subscription")
		}
		b.pong.Store(true)
		advance(45 * time.Second)
		if !a.closed.Load() || b.closed.Load() || members() != 1 || removed != 0 {
			t.Fatal("first disconnect should leave one map subscriber")
		}
		if err := h.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !b.closed.Load() || removed != 1 || len(h.topics) != 0 {
			t.Fatalf("last disconnect: removed=%d topics=%v", removed, h.topics)
		}
	})
}

func TestMapJoinFailureAndMissingTopic(t *testing.T) {
	h, _ := fixture(t)
	c := h.newConn(nil)
	h.subscribe = func(string, nats.MsgHandler) (func() error, error) {
		return nil, nats.ErrConnectionClosed
	}
	if status := c.subscribeMap("jsr"); status != 503 || len(c.subjects) != 0 || len(h.topics) != 0 {
		t.Fatalf("failed join: status=%d subjects=%v topics=%v", status, c.subjects, h.topics)
	}
	h.leave(c, natsub.MapDelta)
}
