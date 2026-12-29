package main

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/messages"
)

// mentionStore adapts the message handler's duplicate ServerFrame to the JSON
// contract in notify-worker/internal/event before the outbox rows are committed.
type mentionStore struct {
	messages.Store
	pool *pgxpool.Pool
}

func (s mentionStore) CreateMessage(ctx context.Context, in messages.CreateInput, emit messages.EmitFunc) (*messages.Record, bool, error) {
	if len(in.MentionCounters) == 0 {
		return s.Store.CreateMessage(ctx, in, emit)
	}
	// Record omits the community. Resolve it before CreateMessage holds a
	// transaction connection so the callback never needs a second connection.
	var communityID int64
	if err := s.pool.QueryRow(ctx, "SELECT community_id FROM channels WHERE id = $1", in.Message.ChannelID).Scan(&communityID); err != nil {
		return nil, false, err
	}
	return s.Store.CreateMessage(ctx, in, mentionEvents(communityID, emit))
}

func mentionEvents(communityID int64, emit messages.EmitFunc) messages.EmitFunc {
	return func(m *messages.Record) ([]messages.OutboxEvent, error) {
		events, err := emit(m)
		if err != nil {
			return nil, err
		}
		for i := range events {
			if events[i].Subject != natsub.NotifyPush {
				continue
			}
			events[i].Payload, err = json.Marshal(map[string]any{
				"kind": "mention", "message_id": m.ID, "channel_id": m.ChannelID,
				"community_id": communityID, "sender_id": m.AuthorID,
				"sender_name": m.Author.DisplayName, "body": m.Body, "recipient_ids": m.Mentions,
			})
			if err != nil {
				return nil, err
			}
		}
		return events, nil
	}
}
