package main

import (
	"bytes"
	"testing"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/messages"
)

func TestMentionEvents(t *testing.T) {
	frame := []byte{0x12, 0x01, 0x00}
	emit := mentionEvents(789, func(*messages.Record) ([]messages.OutboxEvent, error) {
		return []messages.OutboxEvent{
			{ID: 1, Subject: natsub.ChannelMsg(456), Payload: frame},
			{ID: 2, Subject: natsub.NotifyPush, Payload: frame},
		}, nil
	})
	events, err := emit(&messages.Record{
		ID: 123, ChannelID: 456, AuthorID: 42, Author: messages.Author{DisplayName: "Ravi"},
		Body: "@anita hi", Mentions: []int64{7, 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || !bytes.Equal(events[0].Payload, frame) {
		t.Fatalf("unexpected channel events: %+v", events)
	}
	const want = `{"body":"@anita hi","channel_id":456,"community_id":789,"kind":"mention","message_id":123,"recipient_ids":[7,8],"sender_id":42,"sender_name":"Ravi"}`
	if string(events[1].Payload) != want {
		t.Errorf("push payload = %s, want %s", events[1].Payload, want)
	}
}
