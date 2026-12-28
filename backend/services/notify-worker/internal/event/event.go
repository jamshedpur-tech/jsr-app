// Package event defines the push request that core-api publishes on
// natsub.NotifyPush (jsr.notify.push) and notify-worker consumes.
//
// There is no jsr.v1 Protobuf message for this internal work item yet, so the
// payload is a small JSON document:
//
//	{
//	  "kind": "mention",            // "mention" | "dm"
//	  "message_id": 123,            // snowflake of the triggering message
//	  "channel_id": 456,
//	  "community_id": 789,          // 0 for DMs (no community, no mute check)
//	  "sender_id": 42,
//	  "sender_name": "Ravi",
//	  "body": "@anita meet at Jubilee Park?",
//	  "recipient_ids": [7, 8, 9]
//	}
package event

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Push kinds.
const (
	KindMention = "mention"
	KindDM      = "dm"
)

// MaxRecipients bounds the fan-out of a single push request. Larger
// @everyone-style fan-outs must be split by the producer.
const MaxRecipients = 1000

// ErrInvalid wraps every decoding or validation failure. Such messages are
// poison and must be terminated, not redelivered.
var ErrInvalid = errors.New("event: invalid push request")

// Push is one push request.
type Push struct {
	Kind         string  `json:"kind"`
	MessageID    int64   `json:"message_id"`
	ChannelID    int64   `json:"channel_id"`
	CommunityID  int64   `json:"community_id"`
	SenderID     int64   `json:"sender_id"`
	SenderName   string  `json:"sender_name"`
	Body         string  `json:"body"`
	RecipientIDs []int64 `json:"recipient_ids"`
}

// Decode parses and validates data. The returned Push has its recipients
// de-duplicated, sorted, and stripped of the sender and non-positive IDs.
func Decode(data []byte) (Push, error) {
	var p Push
	if err := json.Unmarshal(data, &p); err != nil {
		return Push{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := p.normalize(); err != nil {
		return Push{}, err
	}
	return p, nil
}

func (p *Push) normalize() error {
	switch {
	case p.Kind != KindMention && p.Kind != KindDM:
		return fmt.Errorf("%w: unknown kind %q", ErrInvalid, p.Kind)
	case p.MessageID <= 0:
		return fmt.Errorf("%w: message_id must be positive", ErrInvalid)
	case p.ChannelID <= 0:
		return fmt.Errorf("%w: channel_id must be positive", ErrInvalid)
	case p.CommunityID < 0:
		return fmt.Errorf("%w: community_id must not be negative", ErrInvalid)
	case p.Kind == KindMention && p.CommunityID == 0:
		return fmt.Errorf("%w: mention requires community_id", ErrInvalid)
	case len(p.RecipientIDs) > MaxRecipients:
		return fmt.Errorf("%w: %d recipients exceeds %d", ErrInvalid, len(p.RecipientIDs), MaxRecipients)
	}
	ids := slices.DeleteFunc(slices.Clone(p.RecipientIDs), func(id int64) bool {
		return id <= 0 || id == p.SenderID
	})
	slices.Sort(ids)
	p.RecipientIDs = slices.Compact(ids)
	return nil
}
