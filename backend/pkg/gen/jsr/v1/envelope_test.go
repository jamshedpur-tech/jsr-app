package jsrv1

import (
	"testing"

	"google.golang.org/protobuf/proto"
)

func TestEnvelopeRoundTrip(t *testing.T) {
	const nonce = "7195ac37-ccba-443f-b172-e61075482b5d"
	for _, payload := range []isClientFrame_Payload{
		&ClientFrame_Auth{Auth: &AuthRequest{DeviceId: "phone"}},
		&ClientFrame_SendMessage{SendMessage: &SendMessageRequest{
			ChannelId: 42, ClientNonce: nonce, Body: "hello", Mentions: []int64{7, 8},
		}},
		&ClientFrame_AckRead{AckRead: &AckReadRequest{ChannelId: 42, LastReadId: 99}},
		&ClientFrame_Typing{Typing: &TypingPulse{ChannelId: 42}},
		&ClientFrame_Ping{Ping: &PingFrame{ClientTimeMs: 123}},
		&ClientFrame_Subscribe{Subscribe: &SubscribeChannelsRequest{ChannelIds: []int64{42, 43}}},
	} {
		checkRoundTrip(t, &ClientFrame{Seq: 5, Payload: payload})
	}

	for _, payload := range []isServerFrame_Payload{
		&ServerFrame_AuthOk{AuthOk: &AuthOk{UserId: 7, HeartbeatIntervalMs: 30000}},
		&ServerFrame_MessageCreated{MessageCreated: &MessageCreated{
			Message: &Message{Id: 99, ChannelId: 42, ClientNonce: nonce, Body: "hello"},
		}},
		&ServerFrame_MessageAck{MessageAck: &MessageAck{RefSeq: 5, ClientNonce: nonce, MessageId: 99}},
		&ServerFrame_MessageUpdated{MessageUpdated: &MessageUpdated{Message: &Message{Id: 99, Body: "edited"}}},
		&ServerFrame_MessageDeleted{MessageDeleted: &MessageDeleted{ChannelId: 42, MessageId: 99}},
		&ServerFrame_Typing{Typing: &TypingBroadcast{ChannelId: 42, UserId: 7}},
		&ServerFrame_Presence{Presence: &PresenceDelta{UserId: 7, Online: true}},
		&ServerFrame_ForceResync{ForceResync: &ForceResync{Reason: "gap", RetryAfterMs: 500}},
		&ServerFrame_Pong{Pong: &PongFrame{ClientTimeMs: 123, ServerTimeMs: 124}},
		&ServerFrame_Error{Error: &ErrorFrame{Code: ErrorCode_ERROR_CODE_SLOW_CONSUMER, RefSeq: 5}},
		&ServerFrame_ReactionUpdated{ReactionUpdated: &ReactionUpdated{MessageId: 99, Emoji: "👍", Added: true}},
	} {
		checkRoundTrip(t, &ServerFrame{Payload: payload})
	}
}

func TestEnumRoundTrip(t *testing.T) {
	checkRoundTrip(t, &Channel{Kind: ChannelKind_CHANNEL_KIND_TEXT})
	checkRoundTrip(t, &CreateChannelRequest{Kind: ChannelKind_CHANNEL_KIND_ANNOUNCEMENT})
	checkRoundTrip(t, &RegisterDeviceRequest{Platform: DevicePlatform_DEVICE_PLATFORM_ANDROID_FCM})
	checkRoundTrip(t, &CreateReportRequest{Reason: ReportReason_REPORT_REASON_SPAM})
}

func checkRoundTrip(t *testing.T, want proto.Message) {
	t.Helper()
	m := want.ProtoReflect()
	name := string(m.Descriptor().Name())
	if payload := m.Descriptor().Oneofs().ByName("payload"); payload != nil {
		name += "/" + string(m.WhichOneof(payload).Name())
	}
	t.Run(name, func(t *testing.T) {
		data, err := proto.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		got := m.New().Interface()
		if err := proto.Unmarshal(data, got); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(want, got) {
			t.Fatalf("round trip got %v, want %v", got, want)
		}
	})
}
