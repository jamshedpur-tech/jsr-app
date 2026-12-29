// Run from backend/services/gateway-ws with GOWORK=off to reuse pinned modules.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"slices"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/auth"
	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func encode(m proto.Message) []byte {
	b, e := proto.Marshal(m)
	check(e)
	return b
}

func login() []byte {
	s, e := auth.NewSigner(ed25519.NewKeyFromSeed(make([]byte, 32)))
	check(e)
	token, _, e := s.SignAccessToken(auth.Claims{UserID: 1, DeviceID: "t51", Handle: "jsr_system"}, time.Hour)
	check(e)
	return encode(&pb.ClientFrame{Payload: &pb.ClientFrame_Auth{Auth: &pb.AuthRequest{AccessToken: token}}})
}

func read(ctx context.Context, c *websocket.Conn) *pb.ServerFrame {
	k, b, e := c.Read(ctx)
	check(e)
	if k != websocket.MessageBinary {
		log.Fatal("expected binary")
	}
	f := new(pb.ServerFrame)
	check(proto.Unmarshal(b, f))
	if f.GetError() != nil {
		log.Fatal(f)
	}
	return f
}

func join(authFrame []byte) *websocket.Conn {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, e := websocket.Dial(ctx, "ws://127.0.0.1:8081/ws", nil)
	check(e)
	check(c.Write(ctx, websocket.MessageBinary, authFrame))
	if read(ctx, c).GetAuthOk().GetUserId() != 1 {
		log.Fatal("auth failed")
	}
	for _, f := range []*pb.ClientFrame{
		{Payload: &pb.ClientFrame_Subscribe{Subscribe: &pb.SubscribeChannelsRequest{ChannelIds: []int64{102}}}},
		{Payload: &pb.ClientFrame_Ping{Ping: &pb.PingFrame{ClientTimeMs: 1}}},
	} {
		check(c.Write(ctx, websocket.MessageBinary, encode(f)))
	}
	// Subscribe has no success ACK. The reader processes this ping after bootstrap.
	if read(ctx, c).GetPong().GetClientTimeMs() != 1 {
		log.Fatal("missing barrier pong")
	}
	return c
}

func main() {
	peers := flag.Int("peers", 63, "timed fan-out receivers")
	active := flag.Bool("fanout", false, "run 500 msg/s with an extra k6 observer")
	flag.Parse()
	a := login()
	nc, e := nats.Connect(nats.DefaultURL)
	check(e)
	defer nc.Close()
	if *peers < 1 {
		log.Fatal("positive peer count required")
	}
	if *active {
		fanout(nc, a, *peers)
		return
	}
	idle(nc, a)
}

func idle(nc *nats.Conn, a []byte) {
	const peers = 5000
	ready := make(chan struct{}, peers)
	received := make(chan struct{}, peers)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	ticker := time.NewTicker(51 * time.Millisecond)
	defer ticker.Stop()
	for i := range peers {
		<-ticker.C
		go func() {
			c := join(a)
			ready <- struct{}{}
			m := read(ctx, c).GetMessageCreated().GetMessage()
			if m.GetChannelId() != 102 || m.GetId() != 12345 {
				log.Fatal("missing marker")
			}
			received <- struct{}{}
			<-ctx.Done()
			c.CloseNow()
		}()
		if (i+1)%500 == 0 {
			log.Println("started", i+1)
		}
	}
	for range peers {
		<-ready
	}
	log.Println("joined", peers)
	time.Sleep(35 * time.Second)
	out, e := exec.Command("../../../tests/load/sample.sh", fmt.Sprint(peers)).CombinedOutput()
	fmt.Print(string(out))
	marker := &pb.Message{ChannelId: 102, Id: 12345, Body: "T5.1"}
	check(nc.Publish(natsub.ChannelMsg(102), encode(&pb.ServerFrame{Payload: &pb.ServerFrame_MessageCreated{MessageCreated: &pb.MessageCreated{Message: marker}}})))
	check(nc.FlushTimeout(time.Second))
	for range peers {
		<-received
	}
	log.Println("marker deliveries", peers)
	check(e)
}

// The same monotonic clock timestamps NATS publish and completed WS reads.
// Keep per-peer samples disjoint and verify every sequence before sorting.
func fanout(nc *nats.Conn, a []byte, peers int) {
	const count = 7500
	started := time.Now()
	sent := make([]atomic.Int64, count)
	samples := make([]time.Duration, count*peers)
	ready := make(chan struct{}, peers)
	done := make(chan struct{}, peers)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute+time.Duration(peers)*60*time.Millisecond)
	defer cancel()
	for i := range peers {
		time.Sleep(51 * time.Millisecond)
		c := join(a)
		go func() {
			defer c.CloseNow()
			if read(ctx, c).GetTyping().GetChannelId() != 102 {
				log.Fatal("missing k6 signal")
			}
			ready <- struct{}{}
			for j := range count {
				kind, data, err := c.Read(ctx)
				at := time.Since(started)
				check(err)
				f := new(pb.ServerFrame)
				check(proto.Unmarshal(data, f))
				m := f.GetMessageCreated().GetMessage()
				if kind != websocket.MessageBinary || m.GetChannelId() != 102 || m.GetId() != int64(j+1) {
					log.Fatalf("peer %d expected %d, got %v", i, j+1, f)
				}
				samples[i*count+j] = at - time.Duration(sent[j].Load())
			}
			done <- struct{}{}
		}()
	}

	const image = "grafana/k6@sha256:3d8e5c7f1d53ec59408c2ffbd9943602a0985ffcbd4a2430ec00f3ffca89796e"
	k6 := exec.CommandContext(ctx, "docker", "run", "--rm", "--network=host", "-i",
		"-e", "AUTH", "-e", fmt.Sprintf("COUNT=%d", count), image, "run", "-q", "-")
	k6.Env = append(os.Environ(), "AUTH="+base64.StdEncoding.EncodeToString(a))
	script, err := os.Open("../../../tests/load/ws_fanout.js")
	check(err)
	defer script.Close()
	k6.Stdin = script
	k6.Stdout = os.Stdout
	k6.Stderr = os.Stderr
	check(k6.Start())
	for range peers {
		select {
		case <-ready:
		case <-time.After(30 * time.Second):
			log.Fatal("k6 readiness timeout")
		}
	}
	measured := make(chan struct{})
	go func() {
		for range 5 {
			out, e := exec.Command("../../../tests/load/sample.sh", fmt.Sprint(peers+1)).CombinedOutput()
			fmt.Print(string(out))
			check(e)
		}
		close(measured)
	}()
	subject := natsub.ChannelMsg(102)
	start := time.Now()
	for j := range count {
		m := &pb.Message{Id: int64(j + 1), ChannelId: 102, AuthorId: 1, Body: "T5.1 channel fan-out", CreatedAtMs: time.Now().UnixMilli()}
		data := encode(&pb.ServerFrame{Payload: &pb.ServerFrame_MessageCreated{MessageCreated: &pb.MessageCreated{Message: m}}})
		time.Sleep(time.Until(start.Add(time.Duration(j) * 2 * time.Millisecond)))
		sent[j].Store(int64(time.Since(started)))
		check(nc.Publish(subject, data))
	}
	check(nc.FlushTimeout(time.Second))
	log.Printf("%d publishes through flush in %v", count, time.Since(start))
	for range peers {
		<-done
	}
	check(k6.Wait())
	<-measured
	slices.Sort(samples)
	q := func(p int) time.Duration { return samples[(p*len(samples)+99)/100-1] }
	fmt.Printf("deliveries=%d p50=%v p95=%v p99=%v\n", len(samples), q(50), q(95), q(99))
	if q(95) >= 40*time.Millisecond {
		log.Fatal("p95 exceeded")
	}
}
