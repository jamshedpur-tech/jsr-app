# jamshedpur.tech — Ultra-Lightweight Implementation & Testing Plan

An executable engineering and verification blueprint for **jamshedpur.tech**—a city-scale Discord-like social platform built with a **Kotlin Multiplatform (KMP)** mobile client and **4 ultra-lean Go microservices** communicating over binary **Protobuf** frames, targeting a **₹0/month MVP hosting bill**.

---

## 0. Pinned Versions & Target SLO Budgets

Pin every version in `go.work`, `docker-compose.yml`, and `gradle/libs.versions.toml` on day one to avoid drift across Windows development, CI, and ARM64 production.

| Layer | Component | Pinned Version (Dec 2026) | Key Rationale |
|---|---|---|---|
| **Backend Runtime** | Go | `1.27.5` | Green Tea GC default (~10–40% less GC overhead) + size-specialized allocations |
| **WS Engine** | `github.com/coder/websocket` | `v1.8.17` | Zero-alloc reads/writes, native `context.Context`, concurrent writes, passes Autobahn suite |
| **DB Driver** | `github.com/jackc/pgx/v5` | `v5.13.0` | Binary wire protocol, pooled connections, zero reflection |
| **Auth Tokens** | `aidanwoods.dev/go-paseto` | Latest `v4` line | Ed25519 public tokens (`v4.public`), eliminates JWT `alg` confusion bugs |
| **Migrations** | `github.com/pressly/goose/v3` | Latest (Go 1.26+ required) | Embeds SQL migrations inside the Go binary via `//go:embed` |
| **Broker & Client** | NATS Server / `nats.go` | `v2.15.4` / `v1.56.0` | Single binary, JetStream durability, in-process `ntf` test harness |
| **Presence / Cache** | Valkey / `valkey-go` | `9.2.2` / `v1.0.79+` (Go 1.26+) | Forkless snapshots, LZ4/Zstd compression, B+ tree sorted sets (~43% lower memory) |
| **Primary DB** | PostgreSQL | `19.0` (or `18.6` conservative) | PG 19 adds non-blocking `REPACK (CONCURRENTLY)` and parallel index autovacuum |
| **Contract Tooling** | Buf CLI | Latest Dec 2026 release | `lint`, `breaking`, `generate`, and `protovalidate` across Go and Kotlin |
| **Mobile Core** | Kotlin / Compose Multiplatform | `2.5.0` / `1.13.0` | Shares ~85–90% of networking, DB, state, and UI with Phase 2 iOS |
| **Client Network** | Ktor Client | `3.6.3` | Native OkHttp (Android) / Darwin (iOS), WebSockets, built-in Zstd |
| **Client Protobuf** | Square Wire | `7.2.2` (avoid `8.0.0-alpha04`) | Reflection-free KMP data classes straight from `.proto` |
| **Client DB** | SQLDelight | `2.4.1` (`minSdk = 23`+) | Compile-time verified SQL, near-bare SQLite WAL speed |
| **Image Pipeline** | Coil 3 | `3.7.0` | Coroutine-native LRU + disk cache, WebP/AVIF decoding |
| **Flow Testing** | Cash App Turbine | `1.2.1` | Deterministic `StateFlow`/`SharedFlow` assertions |

### Hard Performance & Efficiency Budgets (Release Gates)

| Metric | Target | Measurement Tool |
|---|---|---|
| Android `.aab` download size (split ABI, arm64) | Under 10 MB | Android Studio APK Analyzer |
| Cold start TTID (warmed Baseline Profile, budget phone) | Under 450 ms (under 300 ms flagship) | Macrobenchmark `StartupTimingMetric` |
| Chat scroll jank (1,000 mixed text/image messages) | Under 1% slow frames (under 16.6 ms / 8.3 ms) | Macrobenchmark `FrameTimingMetric` |
| Idle background battery drain (screen off, 2 hrs) | Under 0.3% / hr (0 persistent wake locks) | Perfetto `android.power` + `dumpsys batterystats` |
| Client send -> UI render (optimistic local write) | Under 16 ms (1 frame) | Manual / Macrobenchmark trace |
| Server send -> peer WS delivery (same region, p95) | Under 40 ms | k6 `k6/websockets` custom trend |
| `gateway-ws` RAM at 5,000 idle connected sockets | Under 250 MB RSS | `docker stats` + Go `pprof` heap |
| Full stack total RAM (all 4 Go services + infra) | Under 1.2 GB idle / under 2.5 GB peak | `docker stats` on ARM64 VM |

---

## 1. Environment & ₹0/mo Infrastructure Setup (Days 1–3)

### 1.1 Oracle Cloud `VM.Standard.A1.Flex` (Oracle Linux 9.8) Deployment
* Always Free Ampere A1 quota: **2 OCPUs and 12 GB RAM total** (1,500 OCPU hours + 9,000 GB hours/month).
* **OS Firewall (`firewalld`) & OCI VCN Security List:**
  * Allow inbound `80/TCP`, `443/TCP`, and `443/UDP` (HTTP/3 QUIC) only.
  * Keep Postgres (`5432`), NATS (`4222`), Valkey (`6379`), and internal Go ports (`8080`, `8081`) strictly on the private Docker bridge network—never exposed to `0.0.0.0`.
  * On **Oracle Linux 9.8**, SELinux is enforcing by default. Append `:Z` to bind-mounted volumes in Docker Compose (`./infra/Caddyfile:/etc/caddy/Caddyfile:ro,Z`) or Podman.
* **Kernel Tuning (`/etc/sysctl.d/99-jsr-ws.conf`):**
  ```ini
  fs.file-max = 2097152
  net.core.somaxconn = 65535
  net.ipv4.ip_local_port_range = 10240 65535
  net.ipv4.tcp_tw_reuse = 1
  net.core.rmem_max = 16777216
  net.core.wmem_max = 16777216
  ```
  Set `nofile` ulimit to `1048576` in `docker-compose.yml` for `caddy` and `gateway-ws`.
* **Cloudflare Edge (`jamshedpur.tech`):**
  * DNS: `api.jamshedpur.tech` (proxied), `ws.jamshedpur.tech` (proxied), `cdn.jamshedpur.tech` (R2 custom domain). Keep future `rtc.jamshedpur.tech` **DNS-only** (grey cloud) for Phase 2 LiveKit.
  * **Cloudflare R2:** Free tier includes 10 GB-month Standard storage, 1M Class A ops, 10M Class B ops, and free egress. Create two buckets (`jsr-media` and `jsr-backups`) with a 1-day lifecycle rule to abort incomplete multipart uploads.
  * **Auth (Zero SMS / DLT cost):** Google Sign-In (OAuth 2.0 Web Client ID) + Email OTP via Resend free tier / Cloudflare Email Routing.

### 1.2 Monorepo Layout

```text
jamshedpur-tech/
├── proto/                      # Single source of truth (managed via buf)
│   ├── buf.yaml
│   ├── buf.gen.yaml            # Generates Go (.pb.go) + KMP Wire (.kt)
│   └── jsr/v1/
│       ├── envelope.proto      # WebSocket binary framing
│       ├── chat.proto          # Messages, channels, delta sync
│       └── auth.proto          # Tokens, profiles, devices
├── backend/
│   ├── go.work                 # Go workspace linking services + shared pkg
│   ├── pkg/                    # Shared snowflake IDs, PASETO auth, RBAC, NATS subjects
│   ├── services/
│   │   ├── gateway-ws/         # Service 1: WebSockets + presence fan-out
│   │   ├── core-api/           # Service 2: Auth, communities, messages, sync
│   │   ├── media-worker/       # Service 3: R2 signing + image validation
│   │   └── notify-worker/      # Service 4: FCM/APNs offline dispatcher
│   └── migrations/             # Raw SQL migrations (goose)
├── mobile/                     # Kotlin Multiplatform (Android P1, iOS P2)
│   ├── gradle/libs.versions.toml
│   ├── shared/                 # KMP: Ktor, Wire Protobuf, SQLDelight, Sync Engine
│   ├── composeApp/             # Shared Compose Multiplatform UI screens
│   ├── androidApp/             # Thin Android shell + FCM + Baseline Profiles
│   ├── voiceFeature/           # Phase 2 Play Dynamic Feature Module (LiveKit)
│   └── iosApp/                 # Phase 2 thin Xcode/SwiftUI host + APNs bridge
└── infra/
    ├── docker-compose.yml      # Local dev + single-node prod stack
    ├── Caddyfile               # HTTP/3 routing for api. / ws. / cdn.
    └── postgres.conf           # Tuned shared_buffers & WAL for ARM64
```

---

## 2. Protobuf Contract (`proto/`)

```yaml
# proto/buf.yaml
version: v2
modules:
  - path: .
lint:
  use: [STANDARD]
breaking:
  use: [WIRE_JSON]
```

```protobuf
// proto/jsr/v1/envelope.proto
syntax = "proto3";
package jsr.v1;

import "jsr/v1/chat.proto";

message ClientFrame {
  uint32 seq = 1; // Monotonic client counter for ack matching
  oneof payload {
    AuthRequest auth = 2;
    SendMessageReq send_message = 3;
    AckReadReq ack_read = 4;
    TypingPulse typing = 5;
    PingFrame ping = 6;
    SubscribeChannelsReq subscribe = 7;
  }
}

message ServerFrame {
  oneof payload {
    AuthOk auth_ok = 1;
    MessageCreated message_created = 2;
    MessageAck message_ack = 3;
    MessageUpdated message_updated = 4;
    MessageDeleted message_deleted = 5;
    TypingBroadcast typing = 6;
    PresenceDelta presence = 7;
    ForceResync force_resync = 8; // Triggered on slow consumer / gap
    PongFrame pong = 9;
    ErrorFrame error = 10;
  }
}
```

---

## 3. PostgreSQL Schema, Partitioning & Outbox

Use **Snowflake IDs (`BIGINT`)**: `41 bits` ms since `2026-01-01T00:00:00Z` | `10 bits` node ID | `12 bits` sequence.

```sql
-- +goose Up
CREATE TABLE users (
    id              BIGINT PRIMARY KEY,
    handle          TEXT UNIQUE NOT NULL CHECK (handle ~ '^[a-z0-9_]{3,24}$'),
    display_name    TEXT NOT NULL CHECK (char_length(display_name) BETWEEN 1 AND 40),
    avatar_key      TEXT,
    email           TEXT UNIQUE NOT NULL,
    verified_badge  SMALLINT NOT NULL DEFAULT 0, -- bitmask: 1=local, 2=college, 4=dev
    is_shadowbanned BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE auth_identities (
    provider        SMALLINT NOT NULL, -- 1=google, 2=email_otp, 3=passkey
    provider_sub    TEXT NOT NULL,
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (provider, provider_sub)
);

CREATE TABLE refresh_tokens (
    token_hash      BYTEA PRIMARY KEY, -- SHA-256 of opaque 32-byte token
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id       TEXT NOT NULL,
    family_id       BIGINT NOT NULL,   -- Reuse detection revokes entire family
    expires_at      TIMESTAMPTZ NOT NULL,
    revoked_at      TIMESTAMPTZ
);
CREATE INDEX idx_refresh_user ON refresh_tokens(user_id) WHERE revoked_at IS NULL;

CREATE TABLE communities (
    id              BIGINT PRIMARY KEY,
    slug            TEXT UNIQUE NOT NULL,
    name            TEXT NOT NULL,
    icon_key        TEXT,
    owner_id        BIGINT NOT NULL REFERENCES users(id),
    invite_code     TEXT UNIQUE NOT NULL,
    is_public       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE channels (
    id              BIGINT PRIMARY KEY,
    community_id    BIGINT NOT NULL REFERENCES communities(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    kind            SMALLINT NOT NULL DEFAULT 0, -- 0=text, 1=announcement, 2=voice(P2)
    slowmode_sec    SMALLINT NOT NULL DEFAULT 0,
    position        SMALLINT NOT NULL DEFAULT 0,
    last_message_id BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX idx_channels_comm ON channels(community_id, position);

CREATE TABLE memberships (
    community_id    BIGINT NOT NULL REFERENCES communities(id) ON DELETE CASCADE,
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role_bits       BIGINT NOT NULL DEFAULT 1, -- RBAC bitmask
    muted_until     TIMESTAMPTZ,
    joined_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (community_id, user_id)
);

CREATE TABLE messages (
    id              BIGINT NOT NULL,
    channel_id      BIGINT NOT NULL,
    author_id       BIGINT NOT NULL,
    client_nonce    UUID NOT NULL,
    body            TEXT NOT NULL CHECK (char_length(body) <= 4000),
    reply_to_id     BIGINT,
    attachments     JSONB,
    mentions        BIGINT[],
    edited_at       TIMESTAMPTZ,
    deleted_at      TIMESTAMPTZ,
    PRIMARY KEY (channel_id, id)
) PARTITION BY RANGE (id);

CREATE UNIQUE INDEX idx_messages_idempotency ON messages(channel_id, author_id, client_nonce, id);

CREATE TABLE read_states (
    user_id         BIGINT NOT NULL,
    channel_id      BIGINT NOT NULL,
    last_read_id    BIGINT NOT NULL DEFAULT 0,
    mention_count   INT NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, channel_id)
);

CREATE TABLE device_tokens (
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id       TEXT NOT NULL,
    platform        SMALLINT NOT NULL, -- 1=android_fcm, 2=ios_apns
    push_token      TEXT NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, device_id)
);

CREATE TABLE reports (
    id              BIGINT PRIMARY KEY,
    reporter_id     BIGINT NOT NULL,
    target_user_id  BIGINT,
    channel_id      BIGINT,
    message_id      BIGINT,
    reason          SMALLINT NOT NULL,
    notes           TEXT,
    status          SMALLINT NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE event_outbox (
    id              BIGINT PRIMARY KEY,
    subject         TEXT NOT NULL,
    payload         BYTEA NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at    TIMESTAMPTZ
);
CREATE INDEX idx_outbox_pending ON event_outbox(id) WHERE published_at IS NULL;
```

---

## 4. The 4 Go Microservices Blueprint

### Shared Workspace (`backend/pkg/`)
* `snowflake`: Lock-free atomic generator with clock-regression guard.
* `auth`: PASETO `v4.public` signer (`core-api` only) and verifier (all services). Access TTL = **15 min**, Refresh TTL = **30 days** with family-reuse revocation.
* `rbac`: Bitmask constants (`PERM_READ`, `PERM_SEND`, `PERM_UPLOAD`, `PERM_MENTION_ALL`, `PERM_DELETE_OTHERS`, `PERM_MANAGE_CHANS`, `PERM_BAN`).
* `natsub`: Centralized subjects (`jsr.chan.<id>.msg`, `jsr.comm.<id>.ctrl`, `jsr.user.<id>.direct`, `jsr.media.verify`, `jsr.notify.push`).

### Service 1: `core-api` (`api.jamshedpur.tech`)
* Auth: `POST /v1/auth/google`, `POST /v1/auth/otp/request` & `/verify`, `POST /v1/auth/refresh`.
* Sync & Bootstrap: `GET /v1/bootstrap` (Protobuf + Zstd), `POST /v1/sync` (batched `{channel_id: last_seen_id}`, capped at 100 msgs/channel).
* Messaging & Communities: `POST /v1/messages`, `GET /v1/channels/{id}/history`, `POST /v1/communities` / `/join`, `POST /v1/devices/push-token`, `POST /v1/reports`.
* **Outbox Relay Loop:** Polls `event_outbox WHERE published_at IS NULL LIMIT 200` every 50 ms (plus in-memory trigger channel), publishes to NATS JetStream with `Msg-Id` deduplication header, marks `published_at`.

### Service 2: `gateway-ws` (`ws.jamshedpur.tech`)
* Authenticates via `ClientFrame.AuthRequest` within 5s (no tokens in query strings).
* Reference-counted NATS subscriptions per channel on each node (500 users in `#general` = **1 NATS subscription**).
* Streams raw Protobuf bytes into bounded send channels (`cap = 64`). On slow consumer overflow, drops frame and closes with `4008` (`ForceResync`).
* 30s WS ping, 45s timeout, Valkey presence `SETEX 65` coalesced via pipeline every 5s.
* Graceful `SIGTERM` broadcasts jittered `ForceResync` (0–3s) and drains over 5s.

### Service 3: `media-worker`
* Mints 60s **Cloudflare R2 pre-signed PUT** URLs enforcing `Content-Type` (`image/webp`, `image/avif`) and max `Content-Length` (2 MB images, 256 KB avatars).
* On `jsr.media.verify`, performs a 512-byte Range read to verify magic bytes (`RIFF....WEBP` or `ftypavif`) and cleans up unconfirmed orphans older than 1 hour.

### Service 4: `notify-worker`
* Durable NATS JetStream pull consumer on `jsr.notify.push` (`AckWait = 30s`, `MaxDeliver = 3`).
* Pipelines `MGET p:<user_id>` in Valkey and checks `muted_until` to suppress pushes for active users.
* Buffers rapid mentions/DMs for **2 seconds** per `(user_id, channel_id)` and sends **1 grouped FCM HTTP v1 data-only message**.

---

## 5. Kotlin Multiplatform (KMP) Client Implementation

* `mobile/shared`: Wire Protobuf models, SQLDelight WAL schema (`jsr.sq`), Ktor HTTP/WebSocket `WsSessionManager` FSM (`DISCONNECTED -> CONNECTING -> AUTHENTICATING -> LIVE -> DRAINING -> BACKOFF`), `DeltaSyncEngine`, and immutable `StateFlow` repositories.
* `mobile/composeApp`: Shared Compose Multiplatform 1.13.0 UI with `LazyColumn(reverseLayout = true)` (mandatory `key` + `contentType`), true-black `#000000` OLED palette, custom VectorDrawables, Coil 3 (100 MB disk / 15% memory cap).
* `mobile/androidApp`: `ProcessLifecycleOwner` (closes WS 5s after `ON_STOP`), `FirebaseMessagingService` (data-only push -> local notification, no background WS), `WorkManager` WebP compressor/uploader (`max 1280px`, quality 78, strips EXIF), R8 Full Mode (`isMinifyEnabled = true`, `isShrinkResources = true`), and `:baselineprofile`.
* **Optimistic Send Flow:** Insert `PENDING` row with UUIDv4 `client_nonce` into SQLDelight (< 16 ms render) -> send `SendMessageReq` -> reconcile on `MessageAck` / `MessageCreated` via `UNIQUE(channel_id, client_nonce)`.

---

## 6. Comprehensive Testing Plan

| Layer | Tooling | What It Verifies | Gate / Frequency |
|---|---|---|---|
| **Protobuf Contract** | `buf lint`, `buf breaking` | Wire backward compatibility for older APKs | Every PR (CI) |
| **Go Unit & Concurrency** | `go test -race -cover`, `testing/synctest` | Snowflake skew, RBAC bitmasks, token reuse, deterministic WS timers | Every PR (CI) |
| **Go Integration** | `testcontainers-go` + NATS `ntf` | SQL partitioning, outbox durability, idempotency, presence suppression | Every PR (CI) |
| **WebSocket Protocol** | Autobahn Testsuite (`wstest`) | RFC 6455 compliance, fragmentation, close handshakes | Weekly / pre-release |
| **Load & Soak Testing** | Grafana `k6` (`k6/websockets`) | 5,000 idle + 500 msg/s fan-out, 2-hour soak, reconnect storm | Pre-Beta |
| **Chaos & Network** | Linux `tc netem` + `docker kill` | 4G<->5G handoff, packet loss, broker pause, slow consumer drop | Pre-Beta |
| **KMP Unit & Flow** | `kotlin.test`, Turbine `1.2.1`, Ktor `MockEngine` | `WsSessionManager` FSM, backoff jitter, `DeltaSyncEngine` merge/dedup | Every PR (CI) |
| **Client DB** | SQLDelight JVM + `verifySqlDelightMigration` | Migrations, out-of-order ack reconciliation | Every PR (CI) |
| **UI & Release Build** | Compose UI Test + **R8 release variant** | Optimistic send, scroll stability, obfuscation crash check | Every PR / nightly |
| **Perf, Size & Battery** | Macrobenchmark, Perfetto, LeakCanary, StrictMode | Cold start, scroll jank, leaks, idle power drain, APK MB | Pre-Beta & release tags |
| **Security & Abuse** | `govulncheck` + automated Go suite + IDOR | Forged PASETO, refresh replay, R2 MIME spoofing, rate limits | Pre-Beta |

---

## 7. CI/CD, Observability & Backups

* **GitHub Actions:** `proto` (`buf lint/breaking`) -> `backend` (`go vet`, `govulncheck`, `go test -race`, Testcontainers) -> `mobile` (`jvmTest`, `verifySqlDelightMigration`, `assembleRelease` size check).
* **Deploy:** Cross-compile static `linux/arm64 CGO_ENABLED=0` binaries into `distroless`/`scratch` images, push to GHCR, roll out via Docker Compose.
* **Backups:** Nightly `pg_dump -Fc | zstd | age -r <pubkey>` uploaded to `jsr-backups` R2 bucket (7 daily + 4 weekly). Test full restore before public launch.

---

## 8. Execution Timeline

* **Week 1:** Monorepo + `buf` Protobuf schemas + local Compose + `goose` DDL + `pkg/` shared libs + Oracle VM / Cloudflare R2.
* **Week 2:** `core-api` (Auth, Bootstrap, Sync, Write + Outbox relay, RBAC, Reports) + unit & Testcontainers tests.
* **Week 3:** `gateway-ws`, `media-worker`, `notify-worker` + `synctest` + Autobahn + k6 load test + `tc netem` chaos drill.
* **Week 4:** KMP `shared` module (SQLDelight, Wire, Ktor WS FSM, Delta Sync, Turbine tests) + `composeApp` core screens.
* **Week 5:** `androidApp` shell (FCM push, WorkManager WebP upload, `ProcessLifecycleOwner` teardown, OLED theme, R8, Baseline Profiles).
* **Week 6:** Oppo F9 Pro & OnePlus 9 Pro Macrobenchmark + Perfetto battery audit + security sweep + backup restore drill + closed beta.
* **Weeks 7–10 (Phase 2):** iOS host (`iosApp`, `Darwin`, Keychain, APNs) + self-hosted **LiveKit SFU** (`rtc.jamshedpur.tech`) via Play Dynamic Feature Module (`:voiceFeature`).

---

## 9. Pre-Launch Sign-Off Checklist

### Infra & Security
- [ ] Confirm OCI A1 headroom stays within 2 OCPU / 12 GB RAM
- [ ] Provision Cloudflare R2 buckets, CORS policy, and 1-day multipart cleanup
- [ ] Verify `firewalld` / OCI list expose only `80/443` TCP+UDP (DB/NATS/Valkey private)
- [ ] Complete encrypted nightly `pg_dump` to R2 and test a full restore
- [ ] Pass RBAC IDOR, PASETO tamper, refresh replay, and MIME-spoof checks

### Backend & Load
- [ ] Pass `buf lint` and `buf breaking` checks in GitHub Actions
- [ ] Pass `go test -race`, `synctest` timer suite, and Testcontainers DB/outbox tests
- [ ] Pass Autobahn WebSocket suite on `gateway-ws`
- [ ] Pass k6 5,000 idle + 500 msg/s fan-out + 2-hour soak test under RAM budget
- [ ] Pass `tc netem` loss/handoff + broker pause chaos drills with zero lost messages

### KMP Android & Perf
- [ ] Pass Turbine WS FSM, Delta Sync, and `verifySqlDelightMigration` tests
- [ ] Smoke-test R8 full-mode release build (Wire, Google Sign-In, Coil, FCM)
- [ ] Verify `arm64` `.aab` download size is under 10 MB in APK Analyzer
- [ ] Record Baseline Profile + Macrobenchmark cold start and scroll on Oppo F9 Pro and OnePlus 9 Pro
- [ ] Verify Perfetto 2-hour screen-off trace shows zero wake locks and zero idle sockets