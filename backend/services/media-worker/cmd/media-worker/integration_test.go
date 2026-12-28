package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/reaper"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/s3signer"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/store"
	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/verify"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
)

// Requires a disposable migrated database with user 1, JetStream and a MinIO bucket.
func TestIntegration(t *testing.T) {
	if os.Getenv("MEDIA_INTEGRATION") != "1" {
		t.Skip("requires isolated stack")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	check(err)
	defer db.Close()
	rows := store.Store{DB: db}
	objects, err := s3signer.FromEnv()
	check(err)
	nc, err := nats.Connect(os.Getenv("NATS_URL"))
	check(err)
	defer nc.Close()
	js, err := jetstream.New(nc)
	check(err)
	check(natsub.EnsureStreams(ctx, js))
	worker := verify.Worker{Rows: rows, Objects: objects}
	consumer, err := worker.Start(ctx, js)
	check(err)
	defer consumer.Stop()
	auth, token := testAuth(t)
	a := api{auth, objects, rows.Insert}
	var approved string
	sweep := reaper.Reaper{Rows: rows, Delete: objects.DeleteObject}
	for _, kind := range []string{"valid", "spoof", "missing", "orphan"} {
		body := []byte("RIFF0000WEBP")
		if kind == "spoof" {
			body = []byte("<html></html>")
		}
		w := request(t, a, token, "chat", "image/webp", int64(len(body)))
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		var res pb.PresignMediaResponse
		check(proto.Unmarshal(w.Body.Bytes(), &res))
		key := res.ObjectKey
		put := func(data []byte, mime, condition string) int {
			req, err := http.NewRequestWithContext(ctx, "PUT", res.UploadUrl, bytes.NewReader(data))
			check(err)
			req.Header.Set("Content-Type", mime)
			if condition != "" {
				req.Header.Set("If-None-Match", condition)
			}
			resp, err := http.DefaultClient.Do(req)
			check(err)
			defer resp.Body.Close()
			return resp.StatusCode
		}
		if kind == "missing" {
			_, err = db.Exec(ctx, "UPDATE media_objects SET created_at=now()-interval '2 minutes' WHERE object_key=$1", key)
			check(err)
			delay, err := worker.Verify(ctx, key)
			check(err)
			var verified bool
			check(db.QueryRow(ctx, "SELECT verified FROM media_objects WHERE object_key=$1", key).Scan(&verified))
			if delay != 0 || verified {
				t.Fatal("missing upload should remain pending without retry")
			}
			// Simulate a PUT completing after the verifier observed a 404.
			if status := put(body, "image/webp", s3signer.PutIfNoneMatch); status != 200 {
				t.Fatalf("late PUT %d", status)
			}
		} else {
			if put(body, "image/avif", s3signer.PutIfNoneMatch) != 403 ||
				put(body[1:], "image/webp", s3signer.PutIfNoneMatch) != 403 {
				t.Fatal("expected signature rejection")
			}
			if status := put(body, "image/webp", ""); status != http.StatusBadRequest {
				t.Fatalf("PUT without If-None-Match returned %d, want 400", status)
			}
			if status := put(body, "image/webp", s3signer.PutIfNoneMatch); status != 200 {
				t.Fatalf("PUT %d", status)
			}
			if status := put(make([]byte, len(body)), "image/webp", s3signer.PutIfNoneMatch); status != http.StatusPreconditionFailed {
				t.Fatalf("replayed PUT returned %d, want 412", status)
			}
		}
		if kind == "orphan" || kind == "missing" {
			check(sweep.Sweep(ctx))
			if _, err := objects.GetRange(ctx, key, 0, 511); err != nil {
				t.Fatal("fresh upload reaped", err)
			}
		}
		_, err = db.Exec(ctx, "UPDATE media_objects SET created_at=now()-interval '2 hours' WHERE object_key=$1", key)
		check(err)
		if kind == "orphan" || kind == "missing" {
			check(sweep.Sweep(ctx))
		} else {
			data, err := proto.Marshal(&pb.Attachment{ObjectKey: key})
			check(err)
			_, err = js.Publish(ctx, natsub.MediaVerify, data)
			check(err)
		}
		for {
			var pending bool
			check(db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM media_objects WHERE object_key=$1 AND NOT verified)", key).Scan(&pending))
			if !pending {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		_, err = objects.GetRange(ctx, key, 0, 511)
		if kind == "valid" {
			approved = key
			check(err)
			var valid bool
			check(db.QueryRow(ctx, "SELECT verified FROM media_objects WHERE object_key=$1", key).Scan(&valid))
			if !valid {
				t.Fatal("not verified")
			}
		} else if !errors.Is(err, s3signer.ErrMissing) {
			t.Fatalf("%s: object not removed: %v", kind, err)
		}
	}
	_, err = objects.GetRange(ctx, approved, 0, 511)
	check(err)
	check(objects.DeleteObject(ctx, approved))
	_, err = db.Exec(ctx, "DELETE FROM media_objects WHERE object_key=$1 AND verified", approved)
	check(err)
}
