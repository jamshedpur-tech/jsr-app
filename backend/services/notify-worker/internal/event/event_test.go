package event

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestDecodeNormalizesRecipients(t *testing.T) {
	p, err := Decode([]byte(`{"kind":"mention","message_id":10,"channel_id":20,"community_id":30,
		"sender_id":7,"sender_name":"Ravi","body":"hi","recipient_ids":[9,7,8,9,0,-1,8]}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if want := []int64{8, 9}; !slices.Equal(p.RecipientIDs, want) {
		t.Fatalf("recipients = %v, want %v", p.RecipientIDs, want)
	}
	if p.Kind != KindMention || p.MessageID != 10 || p.ChannelID != 20 || p.CommunityID != 30 ||
		p.SenderName != "Ravi" || p.Body != "hi" {
		t.Fatalf("unexpected push %+v", p)
	}
}

func TestDecodeDMWithoutCommunity(t *testing.T) {
	p, err := Decode([]byte(`{"kind":"dm","message_id":1,"channel_id":2,"sender_id":3,"recipient_ids":[4]}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if p.CommunityID != 0 || !slices.Equal(p.RecipientIDs, []int64{4}) {
		t.Fatalf("unexpected push %+v", p)
	}
}

func TestDecodeRejectsInvalid(t *testing.T) {
	many := make([]string, MaxRecipients+1)
	for i := range many {
		many[i] = "1"
	}
	cases := map[string]string{
		"not json":          `{`,
		"unknown kind":      `{"kind":"like","message_id":1,"channel_id":1,"community_id":1}`,
		"zero message":      `{"kind":"dm","message_id":0,"channel_id":1}`,
		"zero channel":      `{"kind":"dm","message_id":1,"channel_id":0}`,
		"negative comm":     `{"kind":"dm","message_id":1,"channel_id":1,"community_id":-1}`,
		"mention no comm":   `{"kind":"mention","message_id":1,"channel_id":1}`,
		"too many":          `{"kind":"dm","message_id":1,"channel_id":1,"recipient_ids":[` + strings.Join(many, ",") + `]}`,
		"wrong id type":     `{"kind":"dm","message_id":"x","channel_id":1}`,
		"recipient float":   `{"kind":"dm","message_id":1,"channel_id":1,"recipient_ids":[1.5]}`,
		"recipients object": `{"kind":"dm","message_id":1,"channel_id":1,"recipient_ids":{}}`,
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Decode([]byte(in)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}
