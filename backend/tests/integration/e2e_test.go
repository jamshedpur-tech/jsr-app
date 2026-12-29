//go:build integration

// Run ./run.sh against a fresh, disposable development stack.
package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jamshedpur-tech/jsr-app/backend/migrations"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/httpx"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/klauspost/compress/zstd"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/valkey-io/valkey-go"
	"google.golang.org/protobuf/proto"
)

const core = "http://127.0.0.1:8080/v1/"
const channel = 202

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func database(t *testing.T) *sql.DB {
	t.Helper()
	if os.Getenv("NOTIFY_CONTAINER") == "" {
		t.Fatal("use ./run.sh to create an isolated stack")
	}
	db, err := sql.Open("pgx", "postgres://jsr:localdev@127.0.0.1:5432/jsr?sslmode=disable")
	check(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

func TestEmbeddedMigrationsAndPartitions(t *testing.T) {
	db := database(t)
	// core-api migrated an empty volume. Reapplying must preserve the seed rows.
	check(t, migrations.Up(t.Context(), db))
	var count int
	check(t, db.QueryRow("SELECT count(*) FROM messages WHERE id IN (1001,1002,1003)").Scan(&count))
	if count != 3 {
		t.Fatalf("seed messages: %d", count)
	}
	tx, err := db.Begin()
	check(t, err)
	defer tx.Rollback()
	boundary := int64(31*24*time.Hour/time.Millisecond) << 22
	for id, want := range map[int64]string{boundary - 1: "messages_2026_01", boundary: "messages_2026_02"} {
		var got string
		check(t, tx.QueryRow(`INSERT INTO messages(id,channel_id,author_id,client_nonce,body)
 VALUES($1,101,1,gen_random_uuid(),'boundary') RETURNING tableoid::regclass::text`, id).Scan(&got))
		if got != want {
			t.Fatalf("id %d routed to %s, want %s", id, got, want)
		}
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func call(t *testing.T, url, token string, in, out proto.Message, status int) {
	t.Helper()
	method := "POST"
	if in == nil {
		method = "GET"
	}
	data, err := proto.Marshal(in)
	check(t, err)
	req, err := http.NewRequestWithContext(t.Context(), method, url, bytes.NewReader(data))
	check(t, err)
	req.Header.Set("Content-Type", httpx.ContentTypeProto)
	req.Header.Set("Accept", httpx.ContentTypeProto)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == "GET" {
		req.Header.Set("Accept-Encoding", "zstd")
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	check(t, err)
	defer resp.Body.Close()
	data, err = io.ReadAll(resp.Body)
	check(t, err)
	if resp.StatusCode != status {
		t.Fatalf("%s: %s, want %d", url, resp.Status, status)
	}
	if out == nil {
		return
	}
	if method == "GET" {
		if resp.Header.Get("Content-Encoding") != "zstd" {
			t.Fatal("bootstrap was not compressed")
		}
		decoder, err := zstd.NewReader(nil)
		check(t, err)
		defer decoder.Close()
		data, err = decoder.DecodeAll(data, nil)
		check(t, err)
	}
	check(t, proto.Unmarshal(data, out))
}

func join(t *testing.T, device string) *pb.AuthTokens {
	email := device + "@example.invalid"
	hint := new(pb.OtpRequestResponse)
	call(t, core+"auth/otp/request", "", &pb.OtpRequest{Email: email}, hint, 200)
	if len(hint.GetDevOtpHint()) != 6 {
		t.Fatal("missing development OTP")
	}
	auth := new(pb.AuthTokens)
	call(t, core+"auth/otp/verify", "", &pb.OtpVerifyRequest{Email: email, Otp: hint.GetDevOtpHint(), DeviceId: device}, auth, 200)
	boot := new(pb.BootstrapResponse)
	call(t, core+"bootstrap", auth.AccessToken, nil, boot, 200)
	if boot.GetUser().GetId() == 0 || boot.User.Id != auth.GetUser().GetId() || len(boot.Channels) == 0 {
		t.Fatal("invalid bootstrap")
	}
	community := new(pb.Community)
	call(t, core+"communities/join", auth.AccessToken, &pb.JoinCommunityRequest{Target: &pb.JoinCommunityRequest_CommunityId{CommunityId: 20}}, community, 200)
	if community.Id != 20 {
		t.Fatal("wrong community")
	}
	return auth
}

func TestFullStack(t *testing.T) {
	db := database(t)
	a, b := join(t, "sender"), join(t, "peer")
	call(t, core+"devices/push-token", b.AccessToken, &pb.RegisterDeviceRequest{DeviceId: "peer", Platform: pb.DevicePlatform_DEVICE_PLATFORM_ANDROID_FCM, PushToken: "test-device-peer42"}, nil, 204)
	t.Log("OTP, Zstd bootstrap, join and device registration passed")
	nc, err := nats.Connect(nats.DefaultURL)
	check(t, err)
	defer nc.Close()
	js, err := jetstream.New(nc)
	check(t, err)
	consumer, err := js.Consumer(t.Context(), natsub.StreamNotify, "notify-worker-v1")
	check(t, err)
	// Each mention creates one channel event and one notification. Wait for
	// the durable consumer to acknowledge processing before inspecting logs.
	awaitRelay := func(n uint64) {
		eventually(t, "notify acknowledgements and published outbox", func() bool {
			info, err := consumer.Info(t.Context())
			check(t, err)
			var total, published uint64
			check(t, db.QueryRow("SELECT count(*), count(published_at) FROM event_outbox").Scan(&total, &published))
			return info.AckFloor.Stream == n && total == 2*n && published == total
		})
	}
	vk, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
	check(t, err)
	defer vk.Close()
	key := fmt.Sprintf("p:%d", b.User.Id)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws://127.0.0.1:8081/ws", nil)
	check(t, err)
	defer ws.CloseNow()
	write := func(frame *pb.ClientFrame) {
		data, err := proto.Marshal(frame)
		check(t, err)
		check(t, ws.Write(ctx, websocket.MessageBinary, data))
	}
	read := func() *pb.ServerFrame {
		kind, data, err := ws.Read(ctx)
		check(t, err)
		if kind != websocket.MessageBinary {
			t.Fatal("expected binary frame")
		}
		f := new(pb.ServerFrame)
		check(t, proto.Unmarshal(data, f))
		if f.GetError() != nil {
			t.Fatal(f.GetError())
		}
		return f
	}
	write(&pb.ClientFrame{Seq: 1, Payload: &pb.ClientFrame_Auth{Auth: &pb.AuthRequest{AccessToken: b.AccessToken, DeviceId: "peer"}}})
	if read().GetAuthOk().GetUserId() != b.User.Id {
		t.Fatal("peer authentication failed")
	}
	write(&pb.ClientFrame{Seq: 2, Payload: &pb.ClientFrame_Subscribe{Subscribe: &pb.SubscribeChannelsRequest{ChannelIds: []int64{channel}}}})
	// Ping is processed after Subscribe on the same connection.
	write(&pb.ClientFrame{Seq: 3, Payload: &pb.ClientFrame_Ping{Ping: &pb.PingFrame{}}})
	if read().GetPong() == nil {
		t.Fatal("missing subscription barrier")
	}
	eventually(t, "gateway presence", func() bool {
		n, err := vk.Do(ctx, vk.B().Exists().Key(key).Build()).AsInt64()
		check(t, err)
		return n == 1
	})
	send := func(body, nonce string, status int) *pb.Message {
		msg := new(pb.Message)
		call(t, core+"messages", a.AccessToken, &pb.SendMessageRequest{ChannelId: channel, ClientNonce: nonce, Body: body, Mentions: []int64{b.User.Id}}, msg, status)
		if msg.Id <= 0 || msg.Body != body || msg.AuthorId != a.User.Id || msg.ClientNonce != nonce || msg.ChannelId != channel {
			t.Fatal("unexpected message response")
		}
		return msg
	}
	first := send("online", uuid.NewString(), 201)
	retry := send(first.Body, first.ClientNonce, 200)
	if retry.Id != first.Id {
		t.Fatal("retry changed message ID")
	}
	var copies int
	check(t, db.QueryRow(`SELECT count(*) FROM messages
 WHERE channel_id=$1 AND author_id=$2 AND client_nonce=$3`, channel, a.User.Id, first.ClientNonce).Scan(&copies))
	if copies != 1 {
		t.Fatalf("rows for retried nonce: %d", copies)
	}
	got := read().GetMessageCreated().GetMessage()
	if got.GetId() != first.Id || got.Body != first.Body || got.AuthorId != a.User.Id || got.ChannelId != channel {
		t.Fatal("incorrect realtime message")
	}
	awaitRelay(1)
	if len(pushes(t)) != 0 {
		t.Fatal("online push was not suppressed")
	}
	t.Log("idempotent retry, outbox, binary MessageCreated and online suppression passed")
	check(t, ws.Close(websocket.StatusNormalClosure, "offline"))
	// Simulate expiry of the gateway's 65-second presence lease.
	check(t, vk.Do(ctx, vk.B().Del().Key(key).Build()).Error())
	second := send("gap one", uuid.NewString(), 201)
	third := send("gap two", uuid.NewString(), 201)
	delta := new(pb.SyncResponse)
	call(t, core+"sync", b.AccessToken, &pb.SyncRequest{Cursors: []*pb.SyncChannelCursor{{ChannelId: channel, LastSeenId: first.Id}}}, delta, 200)
	if len(delta.Channels) != 1 || delta.Channels[0].ChannelId != channel {
		t.Fatal("wrong sync channel")
	}
	page := delta.Channels[0]
	if page.HasMore || len(page.Messages) != 2 || page.Messages[0].Id != second.Id || page.Messages[1].Id != third.Id {
		t.Fatal("gap not recovered in order")
	}
	awaitRelay(3)
	logs := pushes(t)
	if len(logs) != 1 || logs[0]["count"] != "2" || logs[0]["latest_message_id"] != fmt.Sprint(third.Id) || logs[0]["channel_id"] != fmt.Sprint(channel) {
		t.Fatalf("unexpected pushes %v", logs)
	}
	t.Log("exclusive sync and one coalesced offline push for two mentions passed")
	testMedia(t, db, js, a.AccessToken)
}

func pushes(t *testing.T) []map[string]string {
	data, err := exec.CommandContext(t.Context(), "docker", "logs", os.Getenv("NOTIFY_CONTAINER")).Output()
	check(t, err)
	var pushes []map[string]string
	for line := range bytes.Lines(data) {
		var entry struct {
			Adapter, Token string
			Data           map[string]string
		}
		check(t, json.Unmarshal(line, &entry))
		if entry.Adapter == "devlog" {
			if entry.Token != "...peer42" {
				t.Fatal("wrong device")
			}
			pushes = append(pushes, entry.Data)
		}
	}
	return pushes
}

func testMedia(t *testing.T, db *sql.DB, js jetstream.JetStream, token string) {
	// A one-pixel WebP and a payload with the same declared MIME but invalid magic.
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	check(t, err)
	for _, valid := range []bool{true, false} {
		body := bytes.Clone(webp)
		if !valid {
			copy(body, "fake")
		}
		p := new(pb.PresignMediaResponse)
		call(t, "http://127.0.0.1:8082/v1/media/presign", token, &pb.PresignMediaRequest{ContentType: "image/webp", ContentLength: int64(len(body)), Purpose: "chat"}, p, 200)
		for _, want := range []int{200, 412} {
			req, err := http.NewRequestWithContext(t.Context(), "PUT", p.UploadUrl, bytes.NewReader(body))
			check(t, err)
			req.Header.Set("Content-Type", "image/webp")
			req.Header.Set("If-None-Match", "*")
			resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
			check(t, err)
			resp.Body.Close()
			if resp.StatusCode != want {
				t.Fatalf("conditional PUT: %s, want %d", resp.Status, want)
			}
		}
		// Advance the DB age beyond the signed PUT window and submit the
		// upload-confirmation job to the live JetStream consumer.
		result, err := db.Exec("UPDATE media_objects SET created_at=now()-interval '2 minutes' WHERE object_key=$1 AND NOT verified", p.ObjectKey)
		check(t, err)
		changed, err := result.RowsAffected()
		check(t, err)
		if changed != 1 {
			t.Fatal("missing pending upload")
		}
		data, err := proto.Marshal(&pb.Attachment{ObjectKey: p.ObjectKey})
		check(t, err)
		_, err = js.Publish(t.Context(), natsub.MediaVerify, data)
		check(t, err)
		eventually(t, "media verification", func() bool {
			var verified bool
			err := db.QueryRow("SELECT verified FROM media_objects WHERE object_key=$1", p.ObjectKey).Scan(&verified)
			if !valid && err == sql.ErrNoRows {
				return true
			}
			check(t, err)
			return valid && verified
		})
	}
	t.Log("presign, conditional WebP PUT, replay rejection and magic-byte acceptance/rejection passed")
}
