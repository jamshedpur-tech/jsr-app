# Toolchain Manifest — jamshedpur.tech (Verified Dec 28, 2026)

All versions below were verified against live Go Proxy, Maven Central, Google Maven, and the 6 InstaBox VMs during Wave 0 (`T0.2`).

## Backend & Infra Pinned Versions
| Component | Pinned Version | Notes |
|---|---|---|
| Go | `1.27.5` (CI/Docker), `>= 1.27.1` (dev VMs) | Green Tea GC default |
| `github.com/coder/websocket` | `v1.8.17` | Binary Protobuf WS engine |
| `github.com/jackc/pgx/v5` | `v5.14.1` | Binary wire PostgreSQL driver |
| `aidanwoods.dev/go-paseto` | `v1.6.0` | Ed25519 `v4.public` PASETO |
| `github.com/pressly/goose/v3` | `v3.30.2` | Embedded SQL migrations |
| `github.com/nats-io/nats.go` | `v1.56.0` | JetStream durable client |
| `github.com/valkey-io/valkey-go` | `v1.0.81` | Pipelined presence & rate limits |
| Buf CLI | `1.76.0` | `lint`, `breaking`, `generate` |
| PostgreSQL | `18-alpine` / `19-alpine` (verify tag in Compose) | Partitioned `messages` + outbox |
| NATS Server | `2.15-alpine` (or `2-alpine`) | JetStream enabled |
| Valkey | `9-alpine` | Presence + token-bucket cache |
| Caddy | `2-alpine` | HTTP/3 QUIC edge proxy |

## Mobile (KMP) Pinned Versions
| Component | Pinned Version | Notes |
|---|---|---|
| JDK | `21` (OpenJDK 21.0.12.1) | Installed on all VMs |
| Android Gradle Plugin (AGP) | `8.13.0` / `9.5.3` (verify KMP compat in T1.7) | R8 Full Mode enabled |
| Kotlin | `2.5.0` | Stable KMP release |
| Compose Multiplatform | `1.13.0` | Shared Android + Phase 2 iOS UI |
| Kotlinx Coroutines | `1.11.0` | Structured concurrency |
| Ktor Client | `3.6.3` | OkHttp (Android) + Darwin (iOS) + Zstd |
| Square Wire | `7.2.2` | Reflection-free KMP Protobuf (avoid `8.0.0-alpha04`) |
| SQLDelight | `2.4.1` | Compile-time SQLite WAL (`minSdk = 23`) |
| Coil 3 | `3.7.0` | Coroutine image loader (100 MB disk / 15% RAM) |
| Cash App Turbine | `1.2.1` | Deterministic `StateFlow`/`SharedFlow` tests |

## Verified Agent Fleet
| Alias | Machine ID | Runtime | Free Disk (`/`) |
|---|---|---|---|
| `codex_binary` | `m_agrgwhpy4buo4p5jqutrhsdaum` | `x86_64`, 4 vCPU, 8 GB RAM, Go 1.27.1, Docker, JDK 21, Buf 1.76.0, Codex 0.177.3 | 8.8 GB |
| `codex_rahultech` | `m_agrgwkvo5pld4xgoiq5obaz4je` | `x86_64`, 4 vCPU, 8 GB RAM, Go 1.27.1, Docker, JDK 21, Buf 1.76.0, Codex 0.177.3 | 9.6 GB |
| `codex_wegoona` | `m_agrgwl5k5zna3wpmzeszv5crgu` | `x86_64`, 4 vCPU, 8 GB RAM, Go 1.27.1, Docker, JDK 21, Buf 1.76.0, Codex 0.177.3 | 9.6 GB |
| `codex_main` | `m_agrgwnusyjunlopkwvvr3tauvu` | `x86_64`, 4 vCPU, 8 GB RAM, Go 1.27.1, Docker, JDK 21, Buf 1.76.0, Codex 0.177.3 | 6.4 GB |
| `codex_rahulraja` | `m_agrgwn57ipdzkz6uzhg5fj65cq` | `x86_64`, 4 vCPU, 8 GB RAM, Go 1.27.1, Docker, JDK 21, Buf 1.76.0, Codex 0.177.3 | 9.3 GB |
| `android_test` | `m_agrifcexgpesv3umtdp3q3kllq` | `x86_64`, 4 vCPU, 8 GB RAM, Android 14 Redroid (`emulator-5554`), `/opt/android-sdk`, Go 1.27.5, JDK 21, Docker | 11 GB + 8.4 GB `/data` |
| `kiro-1..N` | Local headless `kiro-cli 3.14.0` + Cloud | `claude-opus-5.5` (`--effort high`, `--trust-all-tools`) | `/tmp` 5.4 GB tmpfs worktrees |
