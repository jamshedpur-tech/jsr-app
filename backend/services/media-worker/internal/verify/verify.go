package verify

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"time"

	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/s3signer"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
)

func DetectAllowedImageMagic(header []byte) (string, bool) {
	if len(header) < 12 {
		return "", false
	}
	if string(header[:4]) == "RIFF" && string(header[8:12]) == "WEBP" {
		return "image/webp", true
	}
	if string(header[4:8]) != "ftyp" {
		return "", false
	}
	size := int(binary.BigEndian.Uint32(header))
	if size < 16 || size > len(header) || size%4 != 0 {
		return "", false
	}
	for i := 8; i < size; i += 4 {
		if i == 12 {
			continue
		} // minor version, not a brand
		switch string(header[i : i+4]) {
		case "avif", "avis":
			return "image/avif", true
		}
	}
	return "", false
}

type Objects interface {
	GetRange(context.Context, string, int64, int64) ([]byte, error)
	DeleteObject(context.Context, string) error
}
type Pending interface {
	Resolve(context.Context, string, bool, func(string, time.Duration) (bool, error)) error
}

type Worker struct {
	Rows    Pending
	Objects Objects
}

var errWritable = errors.New("upload URL still active")

func (w Worker) Verify(ctx context.Context, key string) (time.Duration, error) {
	var delay time.Duration
	err := w.Rows.Resolve(ctx, key, false, func(mime string, age time.Duration) (bool, error) {
		// Do not approve an object while its presigned PUT can still replace it.
		if age < s3signer.TTL {
			delay = s3signer.TTL - age + time.Second
			return false, errWritable
		}
		header, err := w.Objects.GetRange(ctx, key, 0, 511)
		if err != nil && !errors.Is(err, s3signer.ErrMissing) {
			return false, err
		}
		if detected, ok := DetectAllowedImageMagic(header); err == nil && ok && detected == mime {
			return true, nil
		}
		return false, w.Objects.DeleteObject(ctx, key)
	})
	if errors.Is(err, errWritable) {
		return delay, nil
	}
	return 0, err
}

func (w Worker) Start(ctx context.Context, js jetstream.JetStream) (jetstream.ConsumeContext, error) {
	consumer, err := js.CreateOrUpdateConsumer(ctx, natsub.StreamMedia, jetstream.ConsumerConfig{
		Durable: "media-worker", FilterSubject: natsub.MediaVerify, AckPolicy: jetstream.AckExplicitPolicy, AckWait: 30 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	return consumer.Consume(func(msg jetstream.Msg) {
		var job pb.Attachment
		if proto.Unmarshal(msg.Data(), &job) != nil || job.ObjectKey == "" {
			_ = msg.Term()
			return
		}
		jobCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		delay, err := w.Verify(jobCtx, job.ObjectKey)
		if err != nil {
			slog.Error("verification failed", "error", err)
			delay = 5 * time.Second
		}
		if delay > 0 {
			_ = msg.NakWithDelay(delay)
		} else {
			_ = msg.Ack()
		}
	}, jetstream.PullMaxMessages(1))
}
