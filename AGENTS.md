# AGENTS.md — jamshedpur.tech Engineering & Multi-Agent Contract

Every human, Codex (`gpt-6.3-astra`), and Kiro (`claude-opus-5.5`) agent working in `jamshedpur-tech/jsr-app` MUST follow these rules.

## 1. Mission & Cost Ceiling
- Build **jamshedpur.tech**: a city-scale Discord-like social platform with a **Kotlin Multiplatform (KMP)** mobile client and **4 ultra-lean Go microservices** (`core-api`, `gateway-ws`, `media-worker`, `notify-worker`) communicating over binary **Protobuf** frames.
- **₹0/month MVP hosting ceiling**: OCI Always Free ARM64 (`2 OCPU / 12 GB RAM`), Cloudflare Free + R2 Free, Resend/CF Email OTP (zero SMS/DLT cost), FCM HTTP v1, Public GitHub Actions + GHCR.
- **Zero secrets in Git**: NEVER commit `.env`, API keys, PATs, keystores, or Firebase credentials. Always support both production env-var adapters AND zero-cost local dev/test adapters (MinIO S3-compatible R2, dev Email OTP sink, debug quick-login, no-op FCM logger when creds absent).

## 2. Repository Structure (Strict Ownership)
```text
proto/               # Buf v2 Protobuf single source of truth (jsr.v1)
backend/
  go.work            # Workspace linking pkg + 4 services + tests
  pkg/               # Shared snowflake, auth (PASETO v4.public), rbac, natsub, httpx, gen/
  migrations/        # Goose embedded SQL migrations (PostgreSQL partitioned messages + outbox)
  services/
    core-api/        # Auth, bootstrap, delta sync, messaging, communities, outbox relay
    gateway-ws/      # coder/websocket binary Protobuf hub, Valkey presence, backpressure 4008
    media-worker/    # R2/MinIO pre-signed PUT + 512-byte magic-byte verifier + orphan reaper
    notify-worker/   # NATS JetStream consumer, Valkey MGET suppression, 2s coalescer, FCM v1
  tests/             # integration/ (Testcontainers + NATS ntf), security/
mobile/
  gradle/libs.versions.toml
  shared/            # KMP: Wire Protobuf, SQLDelight WAL, Ktor 3, WsSessionManager FSM, DeltaSync, StateFlow stores
  composeApp/        # Shared Compose Multiplatform UI ("Steel City OLED" + Compose Canvas intro animation)
  androidApp/        # Thin Android shell: ProcessLifecycleOwner, FCM, WorkManager WebP, R8 Full Mode
  baselineprofile/   # Startup & scroll Baseline Profile generator
  benchmark/         # Macrobenchmark StartupTimingMetric & FrameTimingMetric
  voiceFeature/      # Phase 2 Play Dynamic Feature Module scaffold
  iosApp/            # Phase 2 iOS host scaffold
infra/               # ARM64 docker-compose.yml, dev compose, Caddyfile, postgres.conf, OCI & R2 backup scripts
tests/               # autobahn/, load/ (k6), chaos/ (tc netem), backup/
docs/                # toolchain-manifest.md, qa/ reports, DEPLOYMENT.md, COST_AUDIT.md
```

## 3. Pinned Versions & SLO Gates
- Check `docs/toolchain-manifest.md` (once generated in Wave 0), `backend/go.work`, and `mobile/gradle/libs.versions.toml` for exact verified versions. Do NOT upgrade or introduce unapproved dependencies.
- **Release Budgets:**
  - Android split `arm64-v8a` `.aab` download size: **< 10 MB** (no Lottie, no bundled video/raster bloat, R8 Full Mode enabled).
  - Cold start TTID: **< 450 ms** (warm-start skips intro animation).
  - Chat scroll jank (1,000 messages): **< 1% slow frames** (mandatory `key` & `contentType` in `LazyColumn(reverseLayout = true)`).
  - Client optimistic send -> UI render: **< 16 ms** via local SQLDelight insert with UUIDv4 `client_nonce`.
  - Server send -> peer WS delivery p95: **< 40 ms**; `gateway-ws` RSS @ 5,000 idle sockets: **< 250 MB**; full stack RAM: **< 1.2 GB idle / < 2.5 GB peak**.

## 4. "Steel City OLED" Design Tokens
- `CanvasBlack`: `#000000` (primary OLED background)
- `SurfaceObsidian`: `#0B0E14` (channel drawer / sidebars)
- `SurfaceSlate`: `#121722` (cards, composer, sheets)
- `SurfaceHover`: `#1B2230` (active pills, reaction chips)
- `HairlineBorder`: `#242D3F` (1dp dividers)
- `MoltenAmber`: `#FF8A2B` (primary brand accent, active rail indicator, mention badge)
- `ElectricCyan`: `#22D3EE` (online presence, live WS pulse, dev badge)
- `TextPrimary`: `#F4F7FB` | `TextSecondary`: `#94A3B8`
- `DangerCoral`: `#F87171` | `SuccessEmerald`: `#34D399`
- **Layout safety:** Minimum `48dp` touch targets, `maxLines` + `TextOverflow.Ellipsis` on single-line labels, graceful wrapping on `360dp` compact phones AND `1.3x` font scaling (zero horizontal overflow or clipping).

## 5. Git, Branching, Commit & PR Rules
1. **One Task = One Branch = Atomic Commit(s) + PR**: Branch off `main` as `feat/<task-id>-<slug>` or `fix/<task-id>-<slug>`.
2. **Commit immediately upon task completion** using Conventional Commits: `feat(T2.4): implement gateway-ws ref-counted hub`.
3. **Never touch files outside your assigned task scope** unless explicitly coordinated.
4. **Always run local verification** (`buf lint`, `go vet`, `go test -race`, or `./gradlew ...`) before pushing and opening your PR via `gh pr create`.
5. **Cross-Model Review:** Every Codex PR is reviewed by Kiro Opus 5.5; every Kiro PR is reviewed by Codex Astra 6.3. Only the Coordinator merges to `main`.
