# T5.2 chaos and network resilience

**Two of four drills passed.** The verifier exited 1. The failed assertions remain active.

| Drill | Result | Live observation |
|---|---|---|
| 1. Broker pause | FAIL | The outbox drained and JetStream stored 50/50 once each. The WS peer received 52 frames for 50 IDs. ID `131219565198708736` arrived three times. No loss. |
| 2. Valkey restart | FAIL | After three successful logins and two delivered sends, each probe received HTTP 503. Presence recovered in 5.006 s. Login and messaging succeeded afterward on the original connection. |
| 3. Reconnect | PASS | Sync returned 30/30 in exact Snowflake order with zero gaps. |
| 4. Backpressure and drain | PASS | The slow peer received ForceResync and 4008. The healthy peer received 184/184 frames plus a message. Both drain clients received ForceResync and 1001. The gateway exited 0. |

## Reproduction

Run `tests/chaos/run_chaos_drills.sh` from the repository root with Go 1.27, Docker Compose v2 or later with `!reset` support, and free loopback ports 4222, 5432, 6379, 8080 and 8081. The harness uses a fresh project and removes its containers and volumes on exit. It runs all drills and exits nonzero on any failed assertion.

The live run used Linux amd64, Go 1.27.1, Docker Compose v5.6.0 and backend revision `9a77be8` on 2026-12-29 UTC. The harness layers `tests/chaos/compose.yml` over both infra Compose files. It runs PostgreSQL, NATS, Valkey and locally built core-api and gateway-ws binaries mounted in Alpine containers. Gateway auto-restart is disabled to check its exit status. Users authenticate with dev Google tokens and join public community 20 to post in channel 202.

The stock NATS configuration prevented core-api startup. JetStream returned `err_code=10047 description=insufficient storage resources available` for JSR_MEDIA and JSR_NOTIFY. The three streams reserve 1 GiB, 64 MiB and 256 MiB. The harness raises the file store from 1 GB to 2 GB in a temporary copy of nats.conf. No infrastructure or service changes are included.

## What the checks measure

1. During a five-second Docker pause, all 50 POSTs must commit with distinct IDs and 50 unpublished channel rows. After unpause the verifier checks publication timestamps, JetStream payload IDs and outbox headers. It counts live frames separately until a marker on the same channel arrives. The relay retries after two-second publish timeouts. JetStream deduplicates by message header, while the gateway uses a plain NATS subscription in `internal/hub/hub.go` that forwards each received payload.
2. Two independent probes run during `docker restart` of Valkey. One authenticates and the other matches each accepted send to delivery on the existing socket. Each stops at its first error. The presence timer starts before restart and ends when the previously observed `p:<user_id>` key returns with value 1. Core-api's global rate limiter defaults to failing closed when Valkey is unreachable.
3. With no NET_ADMIN capability, the client drops its socket after receiving a cursor message. Another account sends 30 messages. After reauthentication and subscription, the client calls `POST /v1/sync` with that exclusive cursor. The verifier compares the complete page to the 30 acknowledged IDs in order. Snowflake IDs need not be consecutive integers.
4. Two authenticated sockets share a user subscription. Synthetic 64 KiB typing frames published directly to NATS fill the unread socket's queue. Every frame must reach the healthy reader before the next publish. After the drop counter increments, the slow reader resumes to verify ForceResync and close status. The healthy reader must still receive an HTTP-originated message. A separate pair verifies the SIGTERM broadcast and clean process exit.

## Verifier output

```text
=== RUN   TestChaos
=== RUN   TestChaos/1_broker
    drills_test.go:207: NATS paused 5s, pending=50, published=50, JetStream=50/50, duplicates=0, lost=0
    drills_test.go:229: live WS unique=50/50, duplicates=2, lost=0, repeated IDs=[131219565198708736 131219565198708736]
    drills_test.go:231: live delivery mismatch
=== RUN   TestChaos/2_valkey
=== RUN   TestChaos/2_valkey/traffic
=== RUN   TestChaos/2_valkey/traffic/messages
=== PAUSE TestChaos/2_valkey/traffic/messages
=== RUN   TestChaos/2_valkey/traffic/auth
=== PAUSE TestChaos/2_valkey/traffic/auth
=== CONT  TestChaos/2_valkey/traffic/messages
=== CONT  TestChaos/2_valkey/traffic/auth
    drills_test.go:70: auth/google: 503 Service Unavailable {"code":"unavailable","message":"rate limiter unavailable"}
    drills_test.go:269: successful requests during restart=3
=== NAME  TestChaos/2_valkey/traffic/messages
    drills_test.go:86: messages: 503 Service Unavailable {"code":"unavailable","message":"rate limiter unavailable"}
    drills_test.go:269: successful requests during restart=2
=== NAME  TestChaos/2_valkey
    drills_test.go:290: presence restored in 5.006s
    drills_test.go:292: post-restart auth and delivery on original WS passed
=== RUN   TestChaos/3_reconnect
    drills_test.go:319: socket dropped, cursor=131219625181450240, sync=30/30, strictly ascending, gaps=0, last=131219626003533824
=== RUN   TestChaos/4_slow
    drills_test.go:370: healthy peer 184/184 frames + live message, slow peer ForceResync(slow_consumer) close=4008
=== RUN   TestChaos/4_drain
    drills_test.go:387: SIGTERM ForceResync(server_shutdown)=2/2, close=1001, gateway exit=0
--- FAIL: TestChaos (15.02s)
    --- FAIL: TestChaos/1_broker (5.18s)
    --- FAIL: TestChaos/2_valkey (9.17s)
        --- FAIL: TestChaos/2_valkey/traffic (0.00s)
            --- FAIL: TestChaos/2_valkey/traffic/auth (0.06s)
            --- FAIL: TestChaos/2_valkey/traffic/messages (0.07s)
    --- PASS: TestChaos/3_reconnect (0.25s)
    --- PASS: TestChaos/4_slow (0.17s)
    --- PASS: TestChaos/4_drain (0.25s)
FAIL
```
