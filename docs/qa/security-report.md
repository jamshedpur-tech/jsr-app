# Security & Abuse Verification Report (T5.3)

- **Suite:** `backend/tests/security/` (build tag `security`)
- **Code under test:** `feat/T5.3-security-suite` with the F8 fix applied to `cc8c82d`
- **Run date:** 2026-12-29, Go 1.27.1 linux/amd64 for the regression run. Original scan environment: Go 1.27.5 linux/arm64, `govulncheck@v1.11.0` (vuln DB updated 2026-12-16)
- **Result:** **7/7 attack vectors and 92/92 subtests passed** under `-race` with no skips or race reports. F8 is fixed and verified. `govulncheck` reports one **reachable** advisory (GO-2026-6865, `klauspost/compress v1.20.0`) in `pkg`, `gateway-ws` and `media-worker`. See [Findings](#findings).

## How the suite works

The suite attacks the real binaries rather than handler units. `TestMain` builds `core-api`, `gateway-ws` and `media-worker` from the replaced local modules (with `-race`), then starts:

| Process | Configuration |
|---|---|
| `core-api` (dev) | `APP_ENV=dev`, own database |
| `core-api` (prod) | `APP_ENV=prod`, own database, `RESEND_API_KEY` set. `HTTPS_PROXY` + `SSL_CERT_FILE` route `https://api.resend.com` to an in-process fake behind a private CA. The proxy refuses and records any other destination. |
| `gateway-ws` | `CORE_API_URL` = dev core-api |
| `media-worker` | dev database, in-memory path-style S3 fake |

Each test sends from its own `127.0.0.x` source address because core-api keys its rate limits on client IP. Side effects are checked directly in PostgreSQL, NATS and Valkey. Every negative check has a positive control that makes the same request with valid credentials or the right role, so each rejection is attributable to the single mutation under test.

Local infrastructure for this run (outside the repo, all removed afterwards): PostgreSQL 18.7, NATS Server 2.15.4 with JetStream, and Valkey 9.2.2.

## Commands and exact results

```text
$ cd backend/services/core-api
$ JSR_TEST_DATABASE_URL=postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable go test -race ./internal/sync/...
ok  github.com/jamshedpur-tech/jsr-app/backend/services/core-api/internal/sync  2.015s

$ cd ../../tests/security
$ GOWORK=off go vet -tags=security ./...      # ok, no output
$ JSR_SECURITY_DATABASE_URL=postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable \
  JSR_SECURITY_NATS_URL=nats://127.0.0.1:54222 JSR_SECURITY_VALKEY_ADDR=127.0.0.1:56379 \
  JSR_SECURITY_REQUIRE_STACK=1 \
  GOWORK=off go test -tags=security -race -v ./...
--- PASS: TestShadowbanIsolation (0.81s)
    --- PASS: TestShadowbanIsolation/sync_before_deletion (0.01s)
PASS
ok  github.com/jamshedpur-tech/jsr-app/backend/tests/security  9.468s
```

Before the fix, `sync_before_deletion` exposed both the live message and the reaction. The table shows the full run after the fix.

| Test | Result | Subtests |
|---|---|---|
| `TestPASETOTamperingAndForgery` | PASS (0.20s) | 39 |
| `TestRefreshTokenReplayRevokesFamily` | PASS (0.04s) | 0 |
| `TestOTPBruteForceAndProdLeakGuard` | PASS (0.13s) | 4 |
| `TestCrossCommunityIDORAndRBAC` | PASS (0.17s) | 18 |
| `TestShadowbanIsolation` | PASS (0.81s) | 7 |
| `TestMediaMIMESpoofingAndAvatarHijack` | PASS (0.12s) | 20 |
| `TestRateLimiting` | PASS (0.08s) | 4 |

### 1. PASETO tampering and forgery

There are 17 forged tokens. Each is rejected by `pkg/auth.Verifier` (`ErrInvalidToken`; expired tokens also wrap `ErrTokenExpired` and not-yet-valid tokens wrap `ErrTokenNotYetValid`), by core-api `GET /v1/bootstrap` (**401** + `WWW-Authenticate: Bearer`), by media-worker `POST /v1/media/presign` (**401**) and by gateway-ws binary auth (**close 1008**).

The forgeries are: an attacker-key signature, an attacker-key signature claiming the victim's `sub`, a genuine token with `sub` rewritten to the victim (one-byte payload change), a flipped signature bit, a footer appended after signing, expired, not yet valid, wrong `iss`, wrong `aud`, missing `aud`, missing `did`, non-numeric `sub`, `sub=0`, the header swapped to `v4.local`, the header downgraded to `v2.public`, an empty token, and garbage.

| Additional check | Result |
|---|---|
| gateway-ws `?token=<valid>` and `?access_token=<valid>` | HTTP **400** before upgrade |
| core-api `?access_token=<valid>` without header | **401** |
| gateway-ws auth sent as a text frame | close **1008** |
| gateway-ws `device_id` different from the token's `did` | close **1008** |

### 2. Refresh token replay theft detection

1. A login on `sec-phone` returns token R0.
2. Rotating R0 returns R1 (200). The family now has 2 rows, 1 live.
3. Replaying R0 returns **401**, and all rows of that `family_id` get `revoked_at` set (0 live).
4. Refreshing with R1 returns **401**.
5. A second family for the same user (`sec-tablet`) is unaffected. It rejects a refresh with the wrong `device_id` (**401**, no revocation), refreshes with the right one (200), and after logout (204) its next refresh gets **401**.
6. An unknown token gets **401**.

### 3. OTP brute force and production leak guard

| Check | Result |
|---|---|
| Dev control: `/v1/auth/otp/request` | 200 with a 6-digit `dev_otp_hint`, which proves the prod checks are not vacuous |
| Prod `/v1/auth/otp/request`, Protobuf and JSON | 200. The code is mailed to the fake Resend. The response contains no `dev_otp_hint`/`devOtpHint` and not the code bytes. The mailed code then logs in (200). There was no egress other than `api.resend.com:443`. |
| Prod `POST /v1/auth/google` with `dev:<email>:<name>` | **401**, no account created. The same token gets 200 on dev (control). |
| 5 wrong codes, then the correct code | 5 × 401, then the correct code also gets **401**. `email_otps.attempts = 5`. |
| Re-request after the 60 s per-email bucket is cleared | **429** without a hint. `attempts` stays 5 and `code_hash` is unchanged. The correct code still gets **401**, and no account is created. |

### 4. Cross-community IDOR and RBAC escalation

The fixture is a private community with an owner, a member who joined by invite code, an announcement channel (`kind=1`) and two messages. The outsider is only in the seeded community.

| Actor | Request | Status |
|---|---|---|
| non-member | `POST /v1/sync` (foreign channel) | **403** |
| non-member | `POST /v1/sync` (own readable #101 + foreign channel) | **403** for the whole batch (control: #101 alone gets 200) |
| non-member | `GET /v1/communities/{id}/members` | **403** |
| non-member | `POST /v1/communities/{id}/channels` | **403** |
| non-member | `POST /v1/communities/join` (private, by id) | 404 |
| non-member | `GET /v1/channels/{id}/history` | 404 ¹ |
| non-member | `POST /v1/messages` | 404 ¹ |
| non-member | `PATCH` / `DELETE /v1/messages/{id}`, `PUT …/reactions`, `POST /v1/channels/{id}/read` | 404 ¹ |
| non-member | gateway-ws `SubscribeChannelsRequest` to foreign channel | `ErrorFrame{FORBIDDEN}` (control: member subscribes with no error) |
| member | `POST /v1/communities/{id}/channels` | **403** |
| member | `POST /v1/messages` in announcement channel | **403** (control: owner gets 201) |
| member | `DELETE` / `PATCH` the owner's message | **403**. The message is unchanged in history. Control: the owner deletes the member's message (204). |

No denied response contained private message text.

¹ **Deviation from the T5.3 wording, which asks for 403.** All channel- and message-scoped endpoints return **404** to non-members. `messages.Store.ChannelAccess` deliberately makes "not a member" and "no such channel" indistinguishable so private channel IDs cannot be enumerated. Access is denied either way. The suite pins the exact code so a regression in either direction is caught. If 403 is required, `messages.Handler.access` would need a separate membership lookup, at the cost of the anti-enumeration property.

### 5. Shadowban isolation

First, an owner control message arrives on NATS `jsr.chan.<id>.msg`. Then the user is shadowbanned and performs five actions: send (mentioning the owner), edit, react on their own message, react on the owner's message, and delete. All five succeed for the user (201/200/200/200/204).

- **DB writes succeed:** the message row is stored with the edited body, `edited_at` and `deleted_at`. 2 `message_reactions` rows exist.
- **Zero broadcasts:** there are 0 new `event_outbox` rows. `channels.last_message_id` and the owner's `mention_count` are unchanged.
- **Before deletion:** the author sees the live edited body in history. The witness receives the owner control over WebSocket and in history. History hides the message and the 🔥 reaction on the control. The next WebSocket frame is the expected pong.
- **Delta sync passed** before deletion. The witness receives the owner's control message from `POST /v1/sync` without the shadowbanned message or the 🔥 reaction.
- A separate PostgreSQL check with two shadowbanned authors and one ordinary viewer confirmed that hidden rows do not consume page slots. Each query included the viewer's own contributions and excluded other shadowbanned users' contributions, including reactions sharing an emoji.
- **After deletion:** the witness still sees only the owner control in history, without the reaction. The author's history retains the deleted message ID.
- **NATS:** the relay publishes in outbox-ID order. The first frame after the ban is the witness's later control message, with no extra frame within 500 ms and no `jsr.notify.push` for the channel.

### 6. R2 MIME spoofing and avatar hijack

Presign refuses `text/html`, `image/svg+xml`, `image/png`, `application/octet-stream`, `image/webp; charset=utf-8`, `IMAGE/WEBP`, a length of 0, chat > 2 MiB, avatar > 256 KiB and purpose `../avatar` (all **400**).

End to end through the presigned PUT and a `jsr.media.verify` job, media-worker's 512-byte verifier **deleted the row and the S3 object** for each of these uploads:

- HTML, SVG, ELF, PNG, RIFF/WAVE, RIFF-prefixed HTML, truncated RIFF and AVIF declared as `image/webp`
- HTML, ELF, PNG, HEIC and WebP declared as `image/avif`
- HTML declared as an avatar `image/webp`

The WebP, AVIF and avatar WebP controls are minimal valid binary header fixtures with zero padding. They test signature recognition only. Image decoding was not tested. Each was marked `verified=true` and kept.

`PATCH /v1/users/me` returned **400** for each of these `avatar_key` values:

- the victim's real presigned object key
- `avatars/<victim>/…` and `media/<victim>/…`
- `avatars/<me>/../<victim>/…`, `avatars/<me>/./../../media/<victim>/…` and `%2F..%2F` encodings
- a leading `/`
- a bare `avatars/<me>`
- an absolute `https://` URL

Neither user's `avatar_key` changed. Control: `avatars/<me>/own.webp` gets 200.

### 7. Rate limiting

| Check | Result |
|---|---|
| `httpx.RateLimit` + `MemoryRateLimiter` (burst 3 / 2 s, fake clock) | 3 × 204, then **429** `Retry-After: 2` `rate_limited`, then 204 after refill |
| core-api, 300 concurrent requests from one IP (burst 120, 1 token / 50 ms) | `401: 121, 429: 179`. Every 429 has an integer `Retry-After` ≥ 1 and code `rate_limited`. A second IP is unaffected (401). |
| OTP request, same e-mail twice | **429**, `Retry-After` 1..60 |
| OTP request, 6 e-mails from one IP in 30 s | 5 × 200, then **429**, `Retry-After` 1..30 |

## govulncheck

The scan ran with `GOWORK=off govulncheck ./...` in each module, which matches the module graph each service's own `go.mod` resolves.

| Module | Reachable (symbol) findings | Module-level only (not called) | Exit |
|---|---|---|---|
| `backend/pkg` | **GO-2026-6865** `klauspost/compress@v1.20.0` (fixed 1.20.2): `httpx.WriteProto` → `zstd.Encoder.EncodeAll` → `fse`/`huff0` | GO-2026-5932 `x/crypto@v0.57.0` | 3 |
| `services/core-api` | none (uses `compress@v1.20.4`) | GO-2026-5932 `x/crypto@v0.58.0` | 0 |
| `services/gateway-ws` | **GO-2026-6865** `compress@v1.20.0`: `hub.Hub.Metrics` → … → `fse.Decompress`, `huff0.ReadTable` | GO-2026-5932 `x/crypto@v0.57.0` | 3 |
| `services/media-worker` | **GO-2026-6865** `compress@v1.20.0`: `presign` → `httpx.WriteProto`, `store.Orphans` → `pgx.CollectRows` | GO-2026-5932 `x/crypto@v0.57.0` | 3 |
| `services/notify-worker` | none | GO-2026-5932 `x/crypto@v0.57.0` | 0 |
| `backend/tests/security` (`-tags=security`) | none (resolves `compress@v1.20.4`) | — | 0 |

GO-2026-6865 is "Panic on two-block frames". The zstd path is reachable from response encoding, so a crafted input could crash a request goroutine or the process. GO-2026-5932 concerns the unmaintained `x/crypto/openpgp` package, which no module imports.

## Findings

| # | Severity | Finding | Recommended owner action |
|---|---|---|---|
| F1 | Medium | GO-2026-6865 is reachable in `pkg`, `gateway-ws` and `media-worker` (`klauspost/compress v1.20.0`). The `gateway-ws` and `media-worker` Dockerfiles build from each service's own `go.mod`, so those images ship v1.20.0. | Bump `github.com/klauspost/compress` to ≥ v1.20.2 in `pkg`, `gateway-ws` and `media-worker` (core-api is already on v1.20.4). |
| F2 | Low | Media-worker issues avatar keys as `avatar/<uid>/…`, but `PATCH /v1/users/me` only accepts `avatars/<uid>/…` and `media/<uid>/…`. The suite observed **400** for a user's own presigned avatar key. This fails closed, so there is no hijack, but uploaded avatars cannot be set. | Align the prefixes in `users.validProfile` or the presign key format. |
| F3 | Low | `avatar_key` is checked only by prefix. It is not tied to a `media_objects` row that is `verified=true`, so a user can point their own avatar at an unverified or already-deleted key under their prefix. Serving is still gated by what exists in R2. | Require a verified `media_objects` row owned by the caller. |
| F4 | Info | Channel-scoped endpoints return 404 instead of the requested 403 for non-members (see ¹). | Product decision; keep 404 unless clients need 403. |
| F5 | Info | Revoking a refresh family does not invalidate already-issued access tokens. Those stay valid until their 15-minute expiry, and gateway-ws closes sockets at expiry with 1008 `token_expired`. | Accept, or publish a `jsr.user.<id>.direct` session-revocation event on theft detection. |
| F6 | Info | The magic check validates file signatures only. A real RIFF/WEBP or `ftyp avif` header followed by HTML passes, as `media-worker/README.md` documents. | Serve media from an isolated origin with `X-Content-Type-Options: nosniff` and the stored `Content-Type`. |
| F7 | Info (functional) | New accounts auto-join `jamshedpur-tech` with the column default `role_bits = 1` (read only), so they cannot post there. | Insert `rbac.RoleMember` in `auth.Handler.account`. |
| F8 | High | Delta sync exposed a shadowbanned member's live message and reaction to another member. | **FIXED & VERIFIED (92/92 PASS)**. `pageMessages` filters authors before the per-channel limit. `addReactions` filters reactors before aggregation. Both preserve the viewer's own contributions. |

## Notes

- `go mod tidy` rewrites the suite's `go` directive from `go 1.27` to `go 1.27.0`, because the required `core-api` module declares `go 1.27.0`.
- The suite's `go.mod` also replaces `backend/migrations`, since core-api's own replace directive does not apply to dependents. `backend/go.work` is unchanged.
- The suite builds the services with its own merged module graph, which resolves `compress@v1.20.4`. Run-time behaviour is therefore checked against patched compression, while F1 reflects what the per-service builds ship.
- CI wiring for the suite (services for Postgres, NATS and Valkey, plus `JSR_SECURITY_REQUIRE_STACK=1`) is not part of T5.3.
