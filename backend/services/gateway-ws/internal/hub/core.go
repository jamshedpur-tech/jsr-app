package hub

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"google.golang.org/protobuf/proto"
)

var coreClient = &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// A zero status denotes success. Never relay upstream error bodies to peers.
func (c *conn) request(ctx context.Context, path string, msg proto.Message) ([]byte, int) {
	method := http.MethodGet
	var body []byte
	if msg != nil {
		method = http.MethodPost
		var err error
		body, err = proto.Marshal(msg)
		if err != nil {
			return nil, 400
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.h.core+path, bytes.NewReader(body))
	if err != nil {
		return nil, 502
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", httpx.ContentTypeProto)
	req.Header.Set("Content-Type", httpx.ContentTypeProto)
	res, err := coreClient.Do(req)
	if err != nil {
		return nil, 502
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, res.StatusCode
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, httpx.DefaultMaxBodyBytes+1))
	if err != nil || int64(len(data)) > httpx.DefaultMaxBodyBytes {
		return nil, 502
	}
	return data, 0
}

func (c *conn) sendMessage(ctx context.Context, seq uint32, msg *pb.SendMessageRequest) int {
	data, status := c.request(ctx, "/v1/messages", msg)
	if status != 0 {
		return status
	}
	// The HTTP response may contain the stored Message or a compact MessageAck.
	ack := new(pb.MessageAck)
	if proto.Unmarshal(data, ack) != nil || ack.MessageId <= 0 || ack.CreatedAtMs <= 0 {
		m := new(pb.Message)
		if proto.Unmarshal(data, m) != nil || m.Id <= 0 || m.CreatedAtMs <= 0 || m.ChannelId != msg.ChannelId {
			return 502
		}
		ack = &pb.MessageAck{MessageId: m.Id, CreatedAtMs: m.CreatedAtMs}
	}
	if ack.ChannelId != 0 && ack.ChannelId != msg.ChannelId || ack.ClientNonce != "" && ack.ClientNonce != msg.ClientNonce {
		return 502
	}
	out := &pb.MessageAck{RefSeq: seq, ClientNonce: msg.ClientNonce, ChannelId: msg.ChannelId, MessageId: ack.MessageId, CreatedAtMs: ack.CreatedAtMs}
	c.enqueue(encode(&pb.ServerFrame{Payload: &pb.ServerFrame_MessageAck{MessageAck: out}}))
	return 0
}

func (c *conn) ackRead(ctx context.Context, msg *pb.AckReadRequest) int {
	_, status := c.request(ctx, fmt.Sprintf("/v1/channels/%d/read", msg.ChannelId), msg)
	return status
}

// Subscribe replaces the desired channel set. Only core-api can establish
// membership. Validate the entire request before attaching any new subjects.
func (c *conn) replaceChannels(ctx context.Context, ids []int64) int {
	want := map[string]bool{natsub.UserDirect(c.claims.UserID): true}
	if _, joined := c.subjects[natsub.MapDelta]; joined {
		want[natsub.MapDelta] = true
	}
	if len(ids) > 0 {
		data, status := c.request(ctx, "/v1/bootstrap", nil)
		if status != 0 {
			return status
		}
		boot := new(pb.BootstrapResponse)
		if proto.Unmarshal(data, boot) != nil {
			return 502
		}
		allowed := make(map[int64]bool, len(boot.Channels))
		for _, ch := range boot.Channels {
			allowed[ch.Id] = true
		}
		for _, id := range ids {
			if id <= 0 || !allowed[id] {
				return 403
			}
			want[natsub.ChannelMsg(id)] = true
		}
	}
	var added []string
	for subject := range want {
		if _, ok := c.subjects[subject]; ok {
			continue
		}
		if err := c.h.join(c, subject); err != nil {
			for _, s := range added {
				c.h.leave(c, s)
			}
			return 503
		}
		added = append(added, subject)
	}
	for subject := range c.subjects {
		if !want[subject] {
			c.h.leave(c, subject)
		}
	}
	return 0
}

func (c *conn) sendError(seq uint32, status int) {
	code := pb.ErrorCode_ERROR_CODE_INTERNAL
	switch status {
	case 400, 409, 413, 422:
		code = pb.ErrorCode_ERROR_CODE_INVALID_ARGUMENT
	case 401:
		code = pb.ErrorCode_ERROR_CODE_UNAUTHENTICATED
	case 403:
		code = pb.ErrorCode_ERROR_CODE_FORBIDDEN
	case 404:
		code = pb.ErrorCode_ERROR_CODE_NOT_FOUND
	case 429:
		code = pb.ErrorCode_ERROR_CODE_RATE_LIMITED
	}
	e := &pb.ErrorFrame{Code: code, RefSeq: seq, Message: http.StatusText(status)}
	c.enqueue(encode(&pb.ServerFrame{Payload: &pb.ServerFrame_Error{Error: e}}))
}
