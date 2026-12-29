# T5.1 gateway verification

Measured on 2026-12-29 at backend revision `9a77be8`. Linux x86-64 InstaBox, four vCPUs, 7,964 MiB RAM, Go 1.27.1, Docker Compose 5.6.0, PostgreSQL 18.7, NATS 2.15.4, Valkey 9.2.2 and Grafana k6 2.4.0. The generator and services shared the host. These are loopback measurements without TLS, Caddy or WAN latency. Repeat on the target OCI ARM host before treating these as production capacity.

**The tuned test stack passed all four gates.** The original gateway memory setting failed the RSS gate. Deploying the tested settings would require separate infra changes.

| Gate | Tuned measurement | Limit |
|---|---:|---:|
| Gateway RSS at 5,000 idle sockets | 218,488 kB (223,731,712 bytes) | < 250 MB |
| Publish to peer p95 at 500 msg/s | 2.689609 ms | < 40 ms |
| Seven containers, 5,000 idle sockets | 349.562 MiB | < 1.2 GB |
| Seven containers, highest sampled total | 379.999 MiB | < 2.5 GB |

## Reproduction

Use a dedicated Linux Docker host with Bash, Go, Python 3, curl, GNU tar and a hard file limit of at least 20,000. Keep the dev ports free. From the repository root run

```sh
tests/load/stack.sh
tests/autobahn/run.sh
tests/load/peak.sh 153 &
sampler=$!
tests/load/run.sh
wait "$sampler"
tests/load/stack.sh down
```

The stack script builds static service binaries from each pinned module and imports them into local images. It uses the two infra Compose files with project name `t51`. MinIO is omitted because the run performs no object operations. The dev signing fixture is derived at runtime from the public test seed. Use only on an isolated dev stack. Teardown preserves Docker volumes.

**Startup issue.** With the original 1 GiB JetStream file limit, core-api and both workers restarted with NATS error 10047. The three streams in `backend/pkg/natsub/streams.go` reserve 1,024 + 64 + 256 MiB. The test override raises disk capacity to 2 GiB while retaining the 96 MiB JetStream memory store. The infra configuration still needs correction.

## Protocol results

The Go suite passed against the live gateway. It validates the HTTP upgrade and accept digest, client masking enforcement, unmasked server frames, fragmented Protobuf with a 125-byte interleaved control ping and matching pong, application ping/pong, normal close (1000), orphan continuation and fragmented control (1002), text before authentication (1008), and malformed Protobuf (1003). The binary-only endpoint rejected both valid and malformed UTF-8 text with 1003. This does not demonstrate a UTF-8 text decoder. It accepted a 256 KiB unknown field and rejected a 1 MiB + 1 byte message with 1009.

A separate signed user stopped reading during a 192 × 64 KiB direct-message burst. The client then observed `ForceResync(slow_consumer, 1000 ms)` and close 4008. Kernel buffer sizes and scheduling can affect this test. The supplied fuzzingclient profile targets Docker's host alias. Stock echo cases cannot negotiate application authentication. The results cover the Go probes only.

## Idle connections and memory

The Go driver reuses one seeded member (user 1) across 5,000 real sockets. Each verifies AuthOk, subscribes to channel 102 via the gateway's core-api bootstrap check, then waits for a subsequent application pong. Joins are spaced 51 ms apart to respect the 20/s core IP limit. The last socket idles for 35 seconds before sampling, spanning a heartbeat. This exercises connection and channel sharing with one identity. Distinct-user presence and 5,000 private subjects would have different costs.

With the original gateway `GOMEMLIMIT=320MiB`, the post-heartbeat snapshot showed **280,920 kB VmRSS** (287,662,080 bytes) and 291.2 MiB in Docker. This failed the 250,000,000-byte RSS gate. All 5,000 sockets received the same marker. The test override sets `GOMEMLIMIT=195MiB` to encourage earlier Go garbage collection and scavenging. The container cap stays at 384 MiB. Use `GATEWAY_GOMEMLIMIT=320MiB tests/load/stack.sh` to restore the original Go setting for comparison. No production setting has changed.

Docker stats uses cgroup accounting and displays rounded values. The RSS check uses the gateway PID from Docker inspect and multiplies Linux VmRSS kB by 1,024. The two figures measure different things. The table sums the seven displayed Docker readings in MiB. The sampler runs consecutive `docker stats --no-stream` calls and retains the highest simultaneous sum. Shorter spikes may escape sampling. The Go driver and k6 are excluded.

| Container | Original 5k | Tuned empty | Tuned 5k | Tuned peak snapshot |
|---|---:|---:|---:|---:|
| PostgreSQL | 59.7 | 53.97 | 61.17 | 60.86 |
| NATS | 72.32 | 75.05 | 31.39 | 74.06 |
| Valkey | 8.516 | 8.43 | 8.957 | 9.395 |
| core-api | 23.02 | 5.918 | 15.68 | 16.17 |
| gateway-ws | 291.2 | 13.52 | 224.4 | 211.8 |
| media-worker | 10.19 | 3.16 | 3.527 | 3.484 |
| notify-worker | 13.43 | 3.305 | 4.438 | 4.23 |
| Total | 478.376 | 163.353 | 349.562 | 379.999 |

The tuned run reported `gateway_active_connections 5000` and `gateway_active_nats_subscriptions 2`. NATS `/connz?subs=1` showed exactly one `jsr.chan.102.msg` and one `jsr.user.1.direct`. All 5,000 sockets received the channel marker. The highest of 153 consecutive samples occurred at 4,635 connections. NATS memory fell before the final idle sample. Five additional fan-out snapshots peaked at 302.719 MiB. The tuned slow-consumer counter stayed at one after the deliberate overflow test.

## Channel delivery

| Timed deliveries | p50 | p95 | p99 |
|---:|---:|---:|---:|
| 472,500 | 1.157119 ms | 2.689609 ms | 4.494380 ms |

Publishing through final NATS flush took 14.999057076 s. All 63 Go receivers saw all 7,500 events in order. The additional k6 receiver counted 7,500/7,500 (499.448428/s over the whole iteration including setup). Together they received 480,000 channel messages.

Run `tests/load/run.sh fanout` separately or set `PEERS` to change the Go receiver count. The k6 observer authenticates, joins and sends a typing pulse. All timed receivers must see it before publishing starts. The publisher schedules 7,500 binary MessageCreated events on `jsr.chan.102.msg` at 2 ms intervals. Each sample starts immediately before NATS Publish and ends when a complete peer WS read returns, using the same process's monotonic clock. Receivers check channel and sequence. Percentiles use nearest rank across all timed deliveries. k6 independently counts events and is excluded from the latency distribution.

This measures the outbound server event path through NATS and gateway-ws. It excludes client submission, database commit and outbox relay. The idle and throughput scenarios are separate. The sustained test does not establish 2.5 million deliveries per second to 5,000 simultaneous readers.
