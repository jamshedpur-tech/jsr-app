# jamshedpur.tech

A city-scale, Discord-style social platform for Jamshedpur. The Android client is built with Kotlin Multiplatform and Compose Multiplatform. The backend is four small Go services that exchange binary Protobuf frames. The MVP runs on a single Oracle Cloud Always Free ARM64 VM. The hosting bill is **₹0/month while aggregate usage stays inside every free tier**: for example, at most 100 OTP emails per day across all users and under 10 GB-month of R2 storage. [docs/COST_AUDIT.md](docs/COST_AUDIT.md) lists every condition.

[![backend](https://github.com/jamshedpur-tech/jsr-app/actions/workflows/backend.yml/badge.svg)](.github/workflows/backend.yml)
[![mobile](https://github.com/jamshedpur-tech/jsr-app/actions/workflows/mobile.yml/badge.svg)](.github/workflows/mobile.yml)
[![proto](https://github.com/jamshedpur-tech/jsr-app/actions/workflows/proto.yml/badge.svg)](.github/workflows/proto.yml)
[![security](https://github.com/jamshedpur-tech/jsr-app/actions/workflows/security.yml/badge.svg)](.github/workflows/security.yml)

## Screenshots (Android 14 · Stitch Classic OLED)

Redesigned with Google Labs [`@google/stitch-sdk`](https://github.com/google-labs-code/stitch-sdk) (PRs [#42](https://github.com/jamshedpur-tech/jsr-app/pull/42)–[#46](https://github.com/jamshedpur-tech/jsr-app/pull/46)) into a calm, classic, true-black `#000000` OLED interface. Captured live on Android 14 (`emulator-5554` on the `android_test` VM) across compact (`360 dp @ 1.3×` font scale) and flagship (`412 dp @ 1.0×`) viewports, and verified with zero critical/major defects by the Codex `gpt-6.3-astra` visual overflow audit ([visual-audit-stitch-classic.md](docs/qa/visual-audit-stitch-classic.md)).

### Entry, R8 Release Build (`2.66 MB` / `346 ms` cold TTID), Email OTP & Onboarding

| Intro Animation (`360 dp · 1.3×`) | R8 Release Auth (`2.66 MB`) | Email OTP (`360 dp · 1.3×`) | Onboarding (`360 dp · 1.3×`) |
| :---: | :---: | :---: | :---: |
| <img src="docs/screenshots/stitch/01_intro_360dp_13x.png" width="210" alt="JSR Classic OLED Intro Animation" /> | <img src="docs/screenshots/stitch/02_auth_r8_release.png" width="210" alt="R8 Release Auth Screen" /> | <img src="docs/screenshots/stitch/03_otp_360dp_13x.png" width="210" alt="Email OTP 6-Box Verification" /> | <img src="docs/screenshots/stitch/04_onboarding_360dp_13x.png" width="210" alt="Profile Onboarding Screen" /> |

### Real-Time `#general` Chat, Unread Pill, Keyboard Avoidance & Navigation Drawer

| Live `#general` Chat (`412 dp`) | Unread Jump Pill (`360 dp · 1.3×`) | Chat + IME Keyboard (`412 dp`) | Channel Drawer (`412 dp`) |
| :---: | :---: | :---: | :---: |
| <img src="docs/screenshots/stitch/05_chat_live_412dp.png" width="210" alt="Live #general Chat Timeline" /> | <img src="docs/screenshots/stitch/06_chat_unread_360dp_13x.png" width="210" alt="Unread Jump Pill Above Reactions" /> | <img src="docs/screenshots/stitch/07_chat_keyboard_412dp.png" width="210" alt="Chat Composer Above IME Keyboard" /> | <img src="docs/screenshots/stitch/08_drawer_412dp.png" width="210" alt="Community Rail and Channel Sidebar" /> |

### Discover Communities, Profile / Live WS Diagnostics & Members Drawer

| Discover Communities (`412 dp`) | Profile & Live WS Diagnostics (`412 dp`) | Members & Online Presence (`412 dp`) |
| :---: | :---: | :---: |
| <img src="docs/screenshots/stitch/09_discover_412dp.png" width="210" alt="Discover Communities Screen" /> | <img src="docs/screenshots/stitch/10_profile_diag_412dp.png" width="210" alt="Profile Settings and Connection Diagnostics" /> | <img src="docs/screenshots/stitch/11_members_412dp.png" width="210" alt="Members Drawer with Online Presence" /> |

### Jamshedpur Radar — Live City Map (`+114 KB` Pure KMP Compose Engine, Zero `.so` Bloat)

| Live Jamshedpur Map (`412 dp`) | Pin Detail & Channel Link (`360 dp · 1.3×`) | Drop Pin + IME (`360 dp · 1.3×`) |
| :---: | :---: | :---: |
| <img src="docs/screenshots/stitch/12_radar_map_412dp.png" width="210" alt="Jamshedpur Radar Live OLED City Map" /> | <img src="docs/screenshots/stitch/13_radar_detail_360dp_13x.png" width="210" alt="Jamshedpur Radar Pin Detail Sheet" /> | <img src="docs/screenshots/stitch/14_radar_drop_360dp_13x.png" width="210" alt="Jamshedpur Radar Drop Pin Sheet Above IME" /> |

## SLO scorecard

Every number below was measured and is copied directly from its QA report in `docs/qa/`.

| Gate | Budget | Measured | Source |
|---|---:|---:|---|
| `gateway-ws` RSS at 5,000 idle sockets (one identity) | < 250 MB | **223.73 MB** (218,488 kB VmRSS = 223,731,712 bytes) | [load report](docs/qa/load-report.md) |
| Full stack RAM, 7 containers, 5,000 idle sockets (one identity) | < 1.2 GB | **349.562 MiB** | [load report](docs/qa/load-report.md) |
| Full stack RAM, highest sampled total | < 2.5 GB | **379.999 MiB** | [load report](docs/qa/load-report.md) |
| Server publish → peer WS delivery p95 at 500 msg/s, 63 timed receivers | < 40 ms | **2.689609 ms** (p50 1.157119 ms, p99 4.494380 ms, 472,500 timed deliveries) | [load report](docs/qa/load-report.md) |
| Chaos drills (broker pause, Valkey restart, reconnect, backpressure + drain) | all pass | **4/4 PASS** | [chaos report](docs/qa/chaos-report.md) |
| Security suite under `-race` | all pass | **7/7 attack vectors, 92/92 subtests PASS** | [security report](docs/qa/security-report.md) |
| Encrypted backup → R2-compatible store → restore | exact parity | **5/5 tables, 28/28 rows identical by count and SHA-256** | [backup report](docs/qa/backup-restore-report.md) |
| Android `arm64-v8a` release APK (R8 Full Mode), incl. **Jamshedpur Radar** | < 10 MB | **2,771,358 bytes (2.77 MB)** (`+114.8 KB` over pre-Radar `2.66 MB`) | [PR #54](https://github.com/jamshedpur-tech/jsr-app/pull/54) |
| Android release AAB (all ABIs + `voiceFeature`) | < 10 MB | **6,505,330 bytes (6.5 MB)** | [PR #32 release verification](https://github.com/jamshedpur-tech/jsr-app/pull/32) |
| Cold start TTID, R8 release build | < 450 ms | **346 ms** (down from 372 ms pre-redesign) | [Stitch visual audit](docs/qa/visual-audit-stitch-classic.md) |
| Hot resume, R8 release build | n/a | **67 ms** | [Stitch visual audit](docs/qa/visual-audit-stitch-classic.md) |
| Compose UI instrumentation tests (`JsrComposeUiTest`) | all pass | **15/15 PASS, 0 fatal errors** (11 core + 4 Radar `360 dp · 1.3×`) | [PR #54](https://github.com/jamshedpur-tech/jsr-app/pull/54) |
| Visual overflow audit (Codex `gpt-6.3-astra`), 11 Stitch Classic OLED screens | 0 critical or major | **0 critical / 0 major** (`overall_pass: true`; compact OTP IME fixed in [PR #46](https://github.com/jamshedpur-tech/jsr-app/pull/46)) | [Stitch visual audit](docs/qa/visual-audit-stitch-classic.md) |

**Measurement conditions.** The load, chaos, security and backup runs used Linux x86-64 hosts on 2026-12-29 and have not yet been repeated on the OCI ARM64 target. The load run used loopback networking with no TLS, Caddy or WAN latency. The chaos and backup drills ran on local Docker stacks without Caddy. The security suite ran its production-mode `core-api` against an in-process Resend fake behind a local TLS proxy with a private CA.

The load report contains two separate scenarios, and neither establishes a user ceiling. The idle test held 5,000 sockets that all used one user identity (user 1). The latency test timed 63 receivers, plus one k6 observer that counted events without timing them. The gateway RSS figure was measured with `GOMEMLIMIT=195MiB`. With the `320MiB` value in `infra/docker-compose.yml` the same test measured 280,920 kB and failed the gate, so [the deployment runbook](docs/DEPLOYMENT.md#6-host-override-file) applies the tested value.

**Not yet measured.** Chat scroll jank over 1,000 messages (< 1% slow frames) has a Macrobenchmark harness in `mobile/benchmark` (`ChatScrollBenchmark`) and a Baseline Profile generator in `mobile/baselineprofile`, but no device run has been recorded. Optimistic send to render (< 16 ms) has **no benchmark yet**. `DeltaSyncAndOptimisticTest` checks the behavior of the optimistic queue on the JVM but does not time rendering.

## Architecture

```mermaid
flowchart LR
  subgraph Client["Android client · Kotlin Multiplatform"]
    UI["composeApp<br/>Steel City OLED Compose UI"]
    SH["shared<br/>Wire · Ktor 3 · SQLDelight WAL<br/>WsSessionManager · DeltaSync"]
    UI --> SH
  end

  subgraph OCI["OCI Always Free · VM.Standard.A1.Flex · 2 OCPU / 12 GB · Docker Compose"]
    CADDY["Caddy 2<br/>TLS · HTTP/3"]
    CORE["core-api<br/>auth · bootstrap · sync<br/>messages · outbox relay"]
    GW["gateway-ws<br/>binary Protobuf hub"]
    MEDIA["media-worker<br/>presign · magic bytes · reaper"]
    NOTIFY["notify-worker<br/>suppression · 2 s coalescer"]
    PG[("PostgreSQL 18<br/>partitioned messages + outbox")]
    NATS[["NATS JetStream"]]
    VK[("Valkey 9<br/>presence · rate limits")]
  end

  R2[("Cloudflare R2<br/>jsr-media · jsr-backups")]
  FCM["FCM HTTP v1"]
  RESEND["Resend<br/>Email OTP"]

  SH -- "HTTPS Protobuf<br/>api.jamshedpur.tech" --> CADDY
  SH -- "WSS binary frames<br/>ws.jamshedpur.tech" --> CADDY
  SH -- "presigned PUT" --> R2
  CADDY --> CORE
  CADDY -- "/v1/media/*" --> MEDIA
  CADDY --> GW
  GW -- "subscribe authz" --> CORE
  CORE --> PG
  CORE -- "outbox relay" --> NATS
  NATS --> GW
  NATS --> NOTIFY
  NATS -- "jsr.media.verify<br/>(no production publisher yet)" --> MEDIA
  CORE --> VK
  GW --> VK
  NOTIFY --> VK
  NOTIFY --> PG
  MEDIA --> PG
  MEDIA -- "512-byte range GET · DELETE" --> R2
  NOTIFY --> FCM
  FCM -. "push" .-> SH
  CORE --> RESEND
  PG -. "nightly pg_dump · zstd · age" .-> R2
```

**Write path.** The client inserts the message into SQLDelight with a UUIDv4 `client_nonce` and renders it immediately. `core-api` stores the row and an `event_outbox` row in one PostgreSQL transaction. The outbox relay publishes to NATS JetStream, which deduplicates by message header. `gateway-ws` fans the frame out to subscribed sockets and drops repeats against the last 256 IDs per channel. `notify-worker` skips users that Valkey marks online, coalesces mentions for 2 s and sends the rest through FCM.

**Read path.** On reconnect the client calls `POST /v1/sync` with its last Snowflake cursor and receives the gap in order. The chaos drill verified 30/30 messages in exact order with zero gaps.

### Backend services

| Service | Responsibility | Port | `mem_limit` |
|---|---|---:|---:|
| `core-api` | Google ID token and Email OTP login, PASETO v4.public access tokens with rotating refresh families, bootstrap, delta sync, messages, reactions, communities, RBAC, shadowban, reports, transactional outbox relay | 8080 | 256 MiB |
| `gateway-ws` | `coder/websocket` hub for binary Protobuf frames, ref-counted NATS subscriptions, Valkey presence, slow-consumer `ForceResync` + close 4008, SIGTERM drain with close 1001 | 8081 | 384 MiB |
| `media-worker` | SigV4 presigned PUT to R2 bound to `Content-Type`, `Content-Length` and `If-None-Match: *`; 512-byte magic-byte verifier; orphan reaper | 8082 | 128 MiB |
| `notify-worker` | JetStream consumer, Valkey MGET online suppression, 2 s mention coalescer, FCM HTTP v1 sender (logs instead of sending when credentials are absent) | 8083 (internal `/healthz` and `/readyz`) | 128 MiB |

Shared code lives in `backend/pkg`: Snowflake IDs, PASETO auth, RBAC bitmasks, NATS subjects and stream bootstrap (`natsub`), the HTTP Protobuf/Zstd codec and middleware (`httpx`), and generated Protobuf types. Goose migrations in `backend/migrations` are embedded in `core-api` and applied on startup.

### Mobile client

- **`shared`** (KMP): Square Wire Protobuf, Ktor 3 client with single-flight token refresh, SQLDelight in WAL mode, a deterministic `WsSessionManager` state machine with heartbeat watchdog, `DeltaSyncEngine`, `OptimisticSendQueue` and immutable `StateFlow` stores.
- **`composeApp`**: shared Compose Multiplatform UI. It covers the Compose Canvas intro (cold start only), auth and OTP, the community rail and channel drawer, a `LazyColumn(reverseLayout = true)` timeline with `key` and `contentType`, the composer, reactions, the Coil 3 media lightbox, discovery, members, profile and reporting.
- **`androidApp`**: thin shell. It closes the socket 5 s after `ProcessLifecycleOwner` reports background, handles FCM when `google-services.json` is present, and runs WorkManager uploads that re-encode images to WebP Q78 at a 1280 px long edge. Release builds use R8 Full Mode.
- **`baselineprofile`**, **`benchmark`**: startup and scroll profile generation and Macrobenchmark harnesses.
- **`voiceFeature`**, **`iosApp`**: Phase 2 scaffolds.

The **Steel City OLED** theme uses a true-black `#000000` canvas, `#0B0E14` / `#121722` / `#1B2230` surfaces, `#242D3F` hairlines, Molten Amber `#FF8A2B` as the brand accent and Electric Cyan `#22D3EE` for presence. Layouts use 48 dp minimum touch targets and are designed to fit 360 dp phones at 1.3× font scale. The full token list is in [AGENTS.md](AGENTS.md#4-steel-city-oled-design-tokens).

## Quick start (local dev)

Prerequisites: Go 1.27.5, Buf 1.76.0, Docker Compose v2.24 or later and JDK 21. Exact pins are in [docs/toolchain-manifest.md](docs/toolchain-manifest.md).

```bash
make proto-lint                 # buf lint
make proto-gen                  # buf generate
make backend-vet                # go vet ./pkg/... ./services/...
make backend-test               # go test -race -cover

# The dev stack needs the four service images. Build them locally:
for s in core-api gateway-ws media-worker notify-worker; do
  docker build -f backend/services/$s/Dockerfile -t jsr-local/$s:dev backend
done
IMAGE_PREFIX=jsr-local IMAGE_TAG=dev make compose-dev-up
curl -fsS http://127.0.0.1:8080/readyz

make mobile-test                # :shared:jvmTest + SQLDelight migration check
make mobile-release             # R8 release APK + AAB
make compose-dev-down           # stops the stack and DELETES dev volumes
```

The dev override (`infra/docker-compose.dev.yml`) swaps every production adapter for a free local one. Ports bind to `127.0.0.1`: API on 8080, WS on 8081, media on 8082, and MinIO on 9000 with its console on 9001. `notify-worker` serves `/healthz` and `/readyz` on 8083 inside the Compose network; that port is not published.

| Production adapter | Dev adapter |
|---|---|
| Cloudflare R2 | MinIO (`localdev` / `localdev`) with `jsr-media` and `jsr-backups` buckets |
| Resend Email OTP | `OTP_SINK=log`. The code is logged and returned as `dev_otp_hint`. |
| Google ID token | `dev:<email>:<name>` tokens and `DEBUG_QUICK_LOGIN=true` |
| FCM HTTP v1 | Log-only sender when `FCM_CREDENTIALS_JSON` is empty |
| Generated Ed25519 PASETO key | Public zero-seed test key. Never deploy it. |

For the Android emulator, set `MINIO_PUBLIC_ENDPOINT=http://10.0.2.2:9000` before `compose-dev-up` so presigned URLs resolve from the emulator.

The suites behind the scorecard each build their own isolated stack:

```bash
backend/tests/integration/run.sh            # full-stack integration
tests/backup/run_backup_restore_drill.sh    # encrypted backup + restore parity
tests/chaos/run_chaos_drills.sh             # 4 chaos drills
tests/load/stack.sh && tests/load/run.sh    # 5k sockets + fan-out (see docs/qa/load-report.md)
```

To run the security suite, follow [backend/tests/security/README.md](backend/tests/security/README.md). It runs with `GOWORK=off` from its own module.

## Repository map

```text
proto/                 Buf v2 Protobuf source of truth (jsr.v1: auth, chat, envelope)
backend/
  go.work              Links pkg, migrations, 4 services and tests/integration
  pkg/                 snowflake, auth (PASETO v4.public), rbac, natsub, httpx, gen/
  migrations/          Goose SQL: schema, message partitions + indexes, Jamshedpur seed
  services/            core-api, gateway-ws, media-worker, notify-worker (each with Dockerfile)
  tests/               integration/ (full stack), security/ (7 attack vectors)
mobile/
  shared/              KMP data, sync and session layer
  composeApp/          Compose Multiplatform UI
  androidApp/          Android shell, FCM, WorkManager, R8 rules
  baselineprofile/     Baseline Profile generator
  benchmark/           Macrobenchmark startup + frame timing
  voiceFeature/        Phase 2 on-demand dynamic feature
  iosApp/              Phase 2 SwiftUI host
infra/                 ARM64 Compose, dev override, Caddyfile, postgres.conf, nats.conf,
                       sysctl, oci-provision.sh, backup-r2.sh, restore-r2.sh
tests/                 autobahn/, load/ (k6 + Go driver), chaos/, backup/
docs/                  toolchain-manifest.md, qa/ reports, DEPLOYMENT.md, COST_AUDIT.md
.github/workflows/     proto, backend, mobile, security, release (arm64 GHCR images + AAB)
```

## Documentation

- [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md): production runbook for OCI Always Free A1, Cloudflare R2, secrets, launch, backups and restore.
- [docs/COST_AUDIT.md](docs/COST_AUDIT.md): line-by-line ₹0/month audit, the usage conditions it depends on, and scaling thresholds.
- [docs/qa/](docs/qa/): load, chaos, security and backup/restore reports.
- [infra/README.md](infra/README.md): Compose details for single-node deployment.
- [AGENTS.md](AGENTS.md): engineering contract, branching and review rules.

## Contributing

Each task gets its own branch (`feat/<task-id>-<slug>`), uses Conventional Commits, and runs local verification before `gh pr create`. Codex and Kiro PRs are cross-reviewed, and only the Coordinator merges to `main`. Never commit `.env`, keys, keystores, age identities or Firebase files, and keep them in a private directory outside the checkout. `.gitignore` does not cover every secret filename (for example `*.agekey`). The `security` workflow scans tracked files only after a push and recognizes only some filenames and key formats, so treat it as a last check, not a guarantee.
