# T5.2 chaos and network resilience

**4/4 drills passed.** The live Docker harness exited 0.

| Drill | Result | Live observation |
|---|---|---|
| 1. Broker pause | PASS | All 50 pending rows published. JetStream and the WS peer each received 50/50 unique messages with zero duplicates or losses. |
| 2. Valkey restart | PASS | 12 logins and 8 sends with confirmed delivery succeeded during restart. Presence returned in 4.944 s. The original socket continued receiving messages. |
| 3. Reconnect | PASS | Sync returned 30/30 in exact Snowflake order with zero gaps. |
| 4. Backpressure and drain | PASS | The slow peer received ForceResync and 4008. The healthy peer received 248/248 frames plus a message. Both drain clients received ForceResync and 1001. The gateway exited 0. |

## Reproduction

Run `tests/chaos/run_chaos_drills.sh` from the repository root with Go 1.27, Docker Compose v2 or later with `!reset` support, and free loopback ports 4222, 5432, 6379, 8080 and 8081. The harness uses a fresh project and removes its containers and volumes on exit. It runs all drills and exits nonzero on any failed assertion.

The live run used Linux amd64, Go 1.27.1, Docker Compose v5.6.0 and the T5.2 fixes based on `origin/main` at `173c210` on 2026-12-29 UTC. The OCI ARM64 target was not tested. The harness layers `tests/chaos/compose.yml` over both infra Compose files. It runs PostgreSQL, NATS, Valkey and locally built core-api and gateway-ws binaries mounted in Alpine containers. Gateway auto-restart is disabled to check its exit status. Users authenticate with dev Google tokens and join public community 20 to post in channel 202.

The harness uses the repository’s `infra/nats.conf` directly. Its 2 GB file store covers all three JetStream reservations (1 GiB, 64 MiB and 256 MiB).

## What the checks measure

1. During a five-second Docker pause, all 50 POSTs must commit with distinct IDs and 50 unpublished channel rows. After unpause the verifier checks publication timestamps, JetStream payload IDs and outbox headers. It counts live frames separately until a marker on the same channel arrives. The relay retries after two-second publish timeouts. JetStream deduplicates by message header, while the gateway uses a plain NATS subscription in `internal/hub/hub.go` that can receive retries. Before fan-out, the gateway checks each MessageCreated ID against the last 256 distinct IDs on that channel subscription.
2. Two independent probes run during `docker restart` of Valkey. One authenticates and the other matches each accepted send to delivery on the existing socket. Each stops at its first error. The presence timer starts before restart and ends when the previously observed `p:<user_id>` key returns with value 1. Only the global core-api limiter logs `fail_open=true` and skips throttling on Valkey errors. OTP uses per-process IP and minute buckets and a rolling ten-per-mailbox daily cap. Slowmode falls back to a per-process channel and user cooldown. Both paths log structured warnings with `fallback=memory`. The live login probe exercises Google auth. Separate unit tests cover OTP limits and slowmode during outages.
3. With no NET_ADMIN capability, the client drops its socket after receiving a cursor message. Another account sends 30 messages. After reauthentication and subscription, the client calls `POST /v1/sync` with that exclusive cursor. The verifier compares the complete page to the 30 acknowledged IDs in order. Snowflake IDs need not be consecutive integers.
4. Two authenticated sockets share a user subscription. Synthetic 64 KiB typing frames published directly to NATS fill the unread socket's queue. Every frame must reach the healthy reader before the next publish. After the drop counter increments, the slow reader resumes to verify ForceResync and close status. The healthy reader must still receive an HTTP-originated message. A separate pair verifies the SIGTERM broadcast and clean process exit.

## Verifier output

```text
=== RUN   TestChaos
=== RUN   TestChaos/1_broker
    drills_test.go:207: NATS paused 5s, pending=50, published=50, JetStream=50/50, duplicates=0, lost=0
    drills_test.go:229: live WS unique=50/50, duplicates=0, lost=0, repeated IDs=[]
=== RUN   TestChaos/2_valkey
=== RUN   TestChaos/2_valkey/traffic
=== RUN   TestChaos/2_valkey/traffic/messages
=== PAUSE TestChaos/2_valkey/traffic/messages
=== RUN   TestChaos/2_valkey/traffic/auth
=== PAUSE TestChaos/2_valkey/traffic/auth
=== CONT  TestChaos/2_valkey/traffic/messages
=== CONT  TestChaos/2_valkey/traffic/auth
    drills_test.go:269: successful requests during restart=12
=== NAME  TestChaos/2_valkey/traffic/messages
    drills_test.go:269: successful requests during restart=8
=== NAME  TestChaos/2_valkey
    drills_test.go:290: presence restored in 4.944s
    drills_test.go:292: post-restart auth and delivery on original WS passed
=== RUN   TestChaos/3_reconnect
    drills_test.go:319: socket dropped, cursor=131222213536780288, sync=30/30, strictly ascending, gaps=0, last=131222214539218944
=== RUN   TestChaos/4_slow
    drills_test.go:370: healthy peer 248/248 frames + live message, slow peer ForceResync(slow_consumer) close=4008
=== RUN   TestChaos/4_drain
    drills_test.go:387: SIGTERM ForceResync(server_shutdown)=2/2, close=1001, gateway exit=0
--- PASS: TestChaos (15.21s)
    --- PASS: TestChaos/1_broker (5.18s)
    --- PASS: TestChaos/2_valkey (9.07s)
        --- PASS: TestChaos/2_valkey/traffic (0.00s)
            --- PASS: TestChaos/2_valkey/traffic/auth (1.28s)
            --- PASS: TestChaos/2_valkey/traffic/messages (1.29s)
    --- PASS: TestChaos/3_reconnect (0.29s)
    --- PASS: TestChaos/4_slow (0.34s)
    --- PASS: TestChaos/4_drain (0.32s)
PASS
```
