# ₹0/month hosting cost audit

**Audit date:** 2026-12-29. Every free-tier limit below was checked against the vendor's own pricing or documentation page on that date, and the [sources](#sources) list links each one. Every usage figure is either measured in [`docs/qa/`](qa/), derived from a hard limit in the repository (`mem_limit`, upload size caps, retention counts, rate limits), or marked as a planning assumption. Anything not yet measured is labelled as such.

**Result: the MVP hosting bill is ₹0/month only while aggregate usage stays inside every free tier at once.** No line item below is free at any volume. The bill stays at ₹0 under these conditions:

1. **Resend:** at most 100 OTP emails per day and 3,000 per month across all users, retries included. Resend Free refuses mail beyond that rather than billing for it, so this limit costs sign-ins, not money. The per-mailbox and per-IP limits in `core-api` do not cap the total. Requests for 101 distinct mailboxes exhaust a day's quota. See [§3](#3-email-otp-resend-free-vs-sms).
2. **R2 storage:** verified media plus up to 12 backup archives at the daily peak stay under 10 GB-month. Verified media is never deleted, so storage grows every month, and 11 retained archives limit the count of backups, not their size. Any overage is billed from the first extra GB-month. See [§2](#2-cloudflare-free--r2-free).
3. **R2 operations:** Class A stays under 1,000,000 per month, including one operation per 8 MiB multipart part of each backup, and Class B stays under 10,000,000.
4. **OCI:** the tenancy runs only Always Free resources, and outbound data, including the nightly backup uploads, stays under 10 TB per month. OCI budgets are soft alerts evaluated every 24 hours. They do not stop charges. See [§1](#oci-idle-reclamation-risk).
5. **Everything else:** the GitHub repository stays public, CI stays on standard runners, and GHCR keeps container storage free.

The largest measured utilization is 3.09% of the VM's RAM, summed over containers. That figure says nothing about the instance-level metrics that Oracle uses for idle reclamation.

## Line items

| # | Line item | Provider and plan | Free ceiling | MVP usage | Utilization | Cost |
|---|---|---|---|---|---:|---:|
| 1 | Compute | OCI Always Free, `VM.Standard.A1.Flex` | 1,500 OCPU-hours + 9,000 GB-hours per month, i.e. 2 OCPU / 12 GB running 24×7 | 1 instance, 2 OCPU / 12 GB | 100% of the allotment, 0 over | ₹0 |
| 2 | RAM inside the VM | (part of 1) | 12,288 MiB | **349.562 MiB** idle at 5,000 sockets on one identity, **379.999 MiB** highest sample (measured, container sums only, x86-64) | **2.84%–3.09%** of VM RAM | ₹0 |
| 3 | Block storage | OCI Always Free | 200 GB total (minimum 47 GB boot volume) | 100 GB boot volume | 50% | ₹0 |
| 4 | Outbound data | OCI | First 10 TB/month free | API + WS traffic, plus about 35 backup uploads per month (one per night, two on Sundays). Media is served by R2. Not yet measured. | n/a | ₹0 under 10 TB |
| 5 | DNS, TLS, edge rules | Cloudflare Free DNS; Caddy with ACME certificates | Free plan | 2 A records, R2 custom domain, 1 transform rule, 1 cache rule | n/a | ₹0 |
| 6 | Object storage | Cloudflare R2 Free (Standard class) | 10 GB-month | Cumulative verified media + up to 12 archives at the daily peak | Grows monthly. See [R2](#2-cloudflare-free--r2-free) | ₹0 while under 10 GB-month |
| 7 | R2 Class A operations | R2 Free | 1,000,000/month | 1 `PutObject` per upload + per backup: 1 list and 1 `PutObject`, or 2 + one per 8 MiB part for archives over 8 MiB | See [R2](#2-cloudflare-free--r2-free) | ₹0 |
| 8 | R2 Class B operations | R2 Free | 10,000,000/month | 1 range `GetObject` per upload verification + backup download check + public reads that miss the cache | See [R2](#2-cloudflare-free--r2-free) | ₹0 |
| 9 | R2 egress | R2 | Free on every plan | All media downloads | n/a | ₹0 |
| 10 | Email OTP | Resend Free | 3,000 emails/month, **100/day**, app-wide | One email per OTP request, including every retry | See [Email OTP](#3-email-otp-resend-free-vs-sms) | ₹0 (sign-ins fail above the cap) |
| 11 | Push notifications | Firebase Cloud Messaging HTTP v1 | No-cost product (Spark plan) | Offline mentions, coalesced over 2 s | n/a | ₹0 |
| 12 | Google sign-in | Google OAuth client + public signing certificates | No charge | ID token verification against cached Google certificates | n/a | ₹0 |
| 13 | CI | GitHub Actions, public repository | Standard GitHub-hosted runners are free for public repos | proto, backend, mobile, security, release workflows | n/a | ₹0 |
| 14 | Container registry | GitHub Container Registry | Container storage and bandwidth currently free | 4 `linux/arm64` images per release | n/a | ₹0 |
| | **Total** | | | | | **₹0 while conditions 1–5 hold** |

**Not hosting, and so outside the ₹0 ceiling:** the annual `jamshedpur.tech` domain renewal, the one-time Google Play developer registration, and the Apple Developer Program fee once the Phase 2 iOS app ships.

## 1. OCI Ampere A1 compute

### Allotment

Oracle's Always Free documentation grants the first 1,500 OCPU-hours and 9,000 GB-hours per month on `VM.Standard.A1.Flex`, which it equates to 2 OCPUs and 12 GB of memory. On A1, one OCPU is one Arm core. The instance must be in the tenancy's home region. Oracle's compute pricing page still cites the older 3,000 OCPU-hour and 18,000 GB-hour allowance. This audit plans to the lower figure from the Always Free page.

### RAM headroom, measured

Source: [load-report.md](qa/load-report.md), from `docker stats` on Linux x86-64 with 5,000 idle WebSocket sockets that all used one user identity, with the tuned gateway setting (`GOMEMLIMIT=195MiB`). Caddy was not part of the measured stack.

| Container | Tuned, 5,000 sockets (MiB) | Highest-sample snapshot (MiB) | `mem_limit` (MiB) |
|---|---:|---:|---:|
| PostgreSQL | 61.17 | 60.86 | 512 |
| NATS | 31.39 | 74.06 | 192 |
| Valkey | 8.957 | 9.395 | 256 |
| core-api | 15.68 | 16.17 | 256 |
| gateway-ws | 224.4 | 211.8 | 384 |
| media-worker | 3.527 | 3.484 | 128 |
| notify-worker | 4.438 | 4.23 | 128 |
| Caddy | not measured | not measured | 448 |
| **Total** | **349.562** | **379.999** | **2,304** |

Against the 12,288 MiB on the VM:

| Configuration | RAM (MiB) | Share of 12,288 MiB |
|---|---:|---:|
| Tuned, idle at 5,000 sockets | 349.562 | **2.84%** |
| Tuned, highest sample | 379.999 | **3.09%** |
| Original `GOMEMLIMIT=320MiB`, 5,000 sockets | 478.376 | 3.89% |
| Every container at its hard `mem_limit`, Caddy included | 2,304 | 18.75% |

The measured 350–380 MiB (349.562–379.999 MiB) against 12,288 MiB means every measured configuration uses **less than 4%** of RAM in containers. Docker enforces each `mem_limit` as a cgroup cap, so even with every container at its cap the containers cannot exceed 18.75% (2,304 MiB). That leaves at least 9,984 MiB for the OS, Docker and page cache. The gateway RSS gate also passed: 223,731,712 bytes against a 250,000,000-byte limit, which is 89.5% of the gate.

**Caveat.** These numbers come from x86-64 loopback runs with one user identity across all sockets. They are container totals, not the instance memory figure that OCI reports. Re-measure on the A1 (see [DEPLOYMENT.md step 7.5](DEPLOYMENT.md#7-launch-the-stack)).

### CPU

**Not yet measured.** The fan-out test timed 472,500 deliveries in 15 s, about 31,500 deliveries per second, to 63 receivers, with a p95 of 2.689609 ms. That ran on 4 x86-64 vCPUs shared with the load generator. The A1 has 2 Arm cores, so CPU is the first resource to validate on the target.

### Storage

The 100 GB boot volume holds the OS, Docker images (distroless static Go binaries plus Alpine-based Postgres, NATS, Valkey and Caddy), PostgreSQL data, and JetStream. JetStream is capped at `max_file_store: 2GB`, of which the three streams reserve 1,344 MiB. Another 100 GB of free block storage is available if needed.

### Network

OCI includes the first 10 TB of outbound data per month, about 333 GB per day or a 30.9 Mbit/s sustained average. Three kinds of traffic leave the VM:

- API and WebSocket responses to clients. Not yet measured.
- Backup uploads to R2. Each night uploads one archive of size D, and Sundays upload a second for `weekly/`, so about 35 × D per month. At D = 50 MB that is 1.75 GB per month.
- Small provider calls: Resend, FCM and Google certificate fetches.

Images and other media go from R2 to the client and never cross OCI egress. The backup round-trip download, media-worker's 512-byte reads and GHCR image pulls are inbound.

### OCI idle-reclamation risk

Oracle may reclaim an Always Free instance that is idle over 7 days. The instance counts as idle when all three of these hold:

- the 95th percentile of CPU utilization is under 20%;
- network utilization is under 20%;
- memory utilization is under 20% (applies to A1 shapes).

Oracle evaluates the instance's own metrics. The container sums above leave out the OS, the Docker daemon, Caddy and whatever share of the page cache OCI counts, so they cannot establish whether the memory condition is met. After launch, read `MemoryUtilization`, `CpuUtilization` and network metrics for the instance in **OCI Monitoring** (DEPLOYMENT step 7.5). An MVP with light traffic will probably stay under the CPU and network thresholds.

Mitigations, with their limits:

1. **Upgrade the tenancy to Pay As You Go.** Oracle states that Always Free resources stay free after the upgrade and that charges apply only above the Always Free limits. The reclamation clause is written for Always Free instances. Confirm the current terms before relying on this. The trade-off: an account that has not upgraded can use only Always Free resources once the trial ends, which is the strongest guarantee of a zero bill. After the upgrade, anything billable that someone creates or overuses is charged.
2. **Get warned about charges, knowing what the warnings cannot do.**
   - A budget alert at USD 1 (DEPLOYMENT step 2) is a soft limit. OCI evaluates budget alerts every 24 hours and sends email. It never stops a resource, so up to a day of charges can accrue before the alert arrives.
   - A compartment quota that caps A1 at 2 OCPU / 12 GB blocks only extra A1 capacity. It does not block other shapes, block volumes beyond 200 GB, or outbound data beyond 10 TB. Each needs its own quota or a habit of checking.
3. **Keep the nightly backups** (DEPLOYMENT step 8). If the instance is ever reclaimed, recovery is the [full host loss](DEPLOYMENT.md#94-full-host-loss) procedure, with an RPO of up to 24 hours.

Do not generate synthetic load to stay above the thresholds.

## 2. Cloudflare Free + R2 Free

The Cloudflare Free plan covers DNS for `jamshedpur.tech`, the R2 custom domain `media.jamshedpur.tech`, and the response-header and cache rules in DEPLOYMENT step 4.3. TLS for `api.` and `ws.` is issued by Caddy through ACME at no cost.

R2's free tier applies to the **Standard** storage class only, and both buckets use Standard. R2 bills above the free tier automatically and rounds usage up to the next billing unit, so 10.1 GB-month bills as 1 GB-month of overage. Watch **R2 → Metrics**.

### What consumes each meter

| R2 meter | Free per month | What consumes it |
|---|---:|---|
| Storage | 10 GB-month, computed from each day's **peak** | `jsr-media`: every verified chat image (capped at 2 MiB, re-encoded by the client to WebP Q78 at a 1280 px long edge) and avatar (capped at 256 KiB). Nothing in the code deletes verified media. `jsr-backups`: 7 daily + 4 weekly archives retained. `backup-r2.sh` uploads before it prunes, so the daily peak holds 12 archives (7 + 4 retained plus the new upload). Any `hold/` copies from a restore (DEPLOYMENT 9.3). |
| Class A | 1,000,000 | `PutObject` once per upload. A PUT rejected with 412 by `If-None-Match: *` also counts. Per backup publish: 1 `ListObjectsV2` for pruning, plus 1 `PutObject` if the archive is at most 8 MiB, or `CreateMultipartUpload` + 1 `UploadPart` per 8 MiB part + `CompleteMultipartUpload` if larger (AWS CLI defaults `multipart_threshold` and `multipart_chunksize` to 8 MiB). About 35 publishes per month. One-time CORS and lifecycle setup. |
| Class B | 10,000,000 | media-worker's 512-byte range `GetObject` per upload, the backup round-trip download (a `HeadObject` plus `GetObject` calls that AWS CLI may split into 8 MiB ranges), monthly restore drills, and public reads that miss the Cloudflare cache. |
| Free operations | unlimited | `DeleteObject` from the orphan reaper (unverified rows over 1 hour old), the verifier deleting spoofed files, backup pruning, and `AbortMultipartUpload` from the 1-day lifecycle rule. |
| Egress | free | Every media download through `media.jamshedpur.tech`. |

Today, media does not accumulate, because nothing publishes verification jobs and the reaper deletes every upload after about an hour (DEPLOYMENT [gap 9](DEPLOYMENT.md#11-known-gaps-before-go-live)). The budget below assumes that gap is fixed, so that verified media persists.

### Combined budget, with explicit assumptions

None of these inputs is measured. Replace them with real values once they exist: D from the first backup (DEPLOYMENT step 8.3), U and S from `media_objects`.

| Input | Planning value | Why |
|---|---:|---|
| U, chat uploads per day | 200 | Assumption for a small launch |
| S, average stored image | 200 KB | Assumption. The hard cap is 2 MiB. |
| D, encrypted compressed dump | 50 MB | Assumption. Grows with message history. |
| Uncached public reads per upload | 30 | Assumption: 30 devices open each image with no edge cache hit |
| Backup publishes per month | 35 | 30.4 nights + 4.35 Sundays |

| Meter | Formula | Planning result | Free | Share |
|---|---|---:|---:|---:|
| Storage, media | U × S per day, **cumulative** | +0.04 GB every day (+1.2 GB per 30-day month) | | |
| Storage, backups | 12 × D at the daily peak | 0.6 GB | | |
| Storage at the end of month m (not billed) | 1.2 × m + 0.6 GB | 4.2 GB at m = 3; 7.8 GB at m = 6; 10.2 GB at m = 8; 11.4 GB at m = 9 | | |
| Storage billed in month m (30-day average of daily peaks) | 1.2 × (m − 1) + 0.04 × 15.5 + 0.6 = 1.2 × m + 0.02 GB-month | 3.62 at m = 3; 7.22 at m = 6; **9.62 at m = 8**; **10.82 at m = 9** | 10 GB-month | first overage in month 9 |
| Class A | 30 × U + 35 × (1 + 2 + ⌈D / 8 MiB⌉) | 6,000 + 35 × 9 = **6,315** | 1,000,000 | 0.63% |
| Class B | 30 × U × (1 + 30) + 35 × (1 + ⌈D / 8 MiB⌉) | 186,000 + 245 = **186,245** | 10,000,000 | 1.86% |

At D = 50 MB, ⌈D / 8 MiB⌉ = 6 parts. The conclusions:

- **Storage is the binding R2 meter**, and it is a runway, not a steady state. R2 bills the 30-day average of each day's peak, not the month-end size. At this scenario's rate, month 8 ends at 10.2 GB but averages 9.62 GB-month, which is still free. Month 9 averages 10.82 GB-month and is the first month with an overage, billed as 1 GB-month after rounding up. Each extra GB-month costs USD 0.0185, or USD 0.015 until 2027-03-15 for subscriptions started before 2027-01-01. Month 12 ends at 15.0 GB and averages 14.42 GB-month, which bills 5 GB-month after rounding, USD 0.075–0.0925 per month. Small, but no longer ₹0.
- Backups alone break the free tier once 12 × D exceeds 10 GB, at a dump size of about 830 MB, regardless of media.
- Operations have wide headroom. Class A grows by one operation per 8 MiB of archive per publish. A 1 GB archive needs 120 parts, so it adds 35 × 123 ≈ 4,300 Class A operations per month, still under 0.5% of the free amount.

To stay at ₹0 for longer, set a media retention policy (for example, delete attachments of deleted messages and old avatars), lower backup retention, or move backups to another free target. Each of these is a separate task.

### Overage rates

Published rates: Standard storage at USD 0.015/GB-month for subscriptions started before 2027-01-01 (until 2027-03-15), then USD 0.0185/GB-month; Class A at USD 4.50 per million; Class B at USD 0.36 per million; egress stays free.

## 3. Email OTP: Resend Free vs SMS

Resend Free allows **3,000 emails per month with a cap of 100 per day** for the whole account. `core-api` limits OTP requests per mailbox and per IP:

- one request per email address every 60 s;
- at most 10 codes per mailbox per day;
- per IP, a burst of 5 requests, then 1 every 30 s;
- 5 wrong attempts burn the code. The security suite verified this.

None of these is an app-wide cap. The per-IP limit alone allows 5 + 2,880 requests per IP per day across distinct mailboxes, so one address can trigger 100 sends in about 48 minutes. Requests for 101 distinct mailboxes in a day, from any mix of IPs, exhaust the quota. Each "resend code" is another email.

**What happens at the cap.** Resend rejects the send, so the Free plan bills nothing. `core-api` invalidates the undelivered code and answers `503 authentication unavailable`. Every new OTP sign-in then fails until Resend's daily quota resets. Signed-in users are unaffected, because sessions continue through rotating refresh tokens. Email OTP is the only working production login until Google sign-in is wired (DEPLOYMENT gap 6), so hitting the cap locks out every new device for the rest of the day.

**Login plan.** Budget emails, not sign-ins:

| Planning input | Value |
|---|---:|
| Emails per completed sign-in, allowing for retries and typos | 1.25 (assumption) |
| Completed sign-ins per day at the 100-email cap | 80 |
| Completed sign-ins per month at the 3,000-email cap | 2,400, an average of 80 per day |

An OTP email is needed for every new device, reinstall, cleared app data or revoked refresh family. Alert at 80 emails per day in the Resend dashboard. If launch traffic or abuse approaches the cap, the options are: wire Google sign-in in the Android shell (free, server side ready), add an app-wide daily OTP budget in `core-api` so the cap fails predictably (a code change), or move to Resend Pro at USD 20/month for 50,000 emails with no daily limit (paid).

**SMS comparison.** SMS OTP is common in India but costs money from the first message:

| | Resend Free email OTP | Indian SMS OTP (DLT route) |
|---|---:|---:|
| Per OTP | ₹0 (within 100/day and 3,000/month) | ₹0.10–₹0.45 per delivered OTP |
| Fixed fee | ₹0 | DLT registration about ₹5,900/year incl. GST (≈ ₹491.67/month) |
| **3,000 OTPs/month** | **₹0** | **₹791.67–₹1,841.67/month** |
| Onboarding | DNS records for DKIM/SPF | DLT entity, sender ID and template registration |

Email OTP therefore saves ₹791.67–₹1,841.67 a month at the Resend Free volume. AGENTS.md also sets a zero SMS/DLT cost requirement.

## 4. Firebase Cloud Messaging HTTP v1

Firebase lists Cloud Messaging as a no-cost product on every plan, including the Spark plan, which needs no payment method. The HTTP v1 API allots 600,000 quota tokens per one-minute bucket per project. `notify-worker` sends far fewer requests than that for two reasons. It skips users that Valkey marks online, and it merges mentions inside a 2 s window: the integration test confirmed that two mentions produced one offline push. With no `FCM_CREDENTIALS_JSON`, the worker uses a log-only sender and makes no external calls.

## 5. GitHub Actions + GHCR

- **Actions:** standard GitHub-hosted runners are free in public repositories and do not draw from the included compute allowance. All five workflows run on standard `ubuntu-latest` or `ubuntu-24.04` runners. The release job builds `linux/arm64` images with QEMU on those runners. Larger runners are billed even for public repos, so do not switch to them.
- **GHCR:** GitHub currently charges nothing for Container registry storage or bandwidth and has promised at least one month's notice before changing that. Set the `jsr-*` packages to public.
- **Keep the repository public.** A private repository on GitHub Free for organizations would draw from USD 12 of included compute and 500 MB of shared artifact and Packages storage per month.

## 6. Google OAuth

`core-api` verifies Google ID tokens locally. It fetches Google's public certificates from `https://www.googleapis.com/oauth2/v1/certs` and caches the whole set, so each login costs no paid API call. Creating the OAuth clients costs nothing.

## Scaling thresholds

### What "5,000 concurrent users" means here

No test has established a user ceiling. The [load report](qa/load-report.md) ran two separate scenarios, both on x86-64 loopback:

| Scenario | Sockets | Identities | Measured | Not shown |
|---|---|---|---|---|
| Idle | 5,000 | One. The Go driver signs every token for user 1, so the gateway held 2 NATS subscriptions in total (`jsr.chan.102.msg` and `jsr.user.1.direct`). | 218,488 kB gateway RSS; 349.562 MiB containers idle; 379.999 MiB highest sample | Per-user presence keys, 5,000 direct subjects, any delivery load |
| Fan-out | 63 timed Go receivers plus 1 k6 observer, which counted events but was not timed | Seeded test user | 7,500 events at 500 msg/s, 472,500 timed deliveries, p95 2.689609 ms | Latency with 5,000 readers (2.5 million deliveries per second), client submission, database commit and outbox relay |

So 5,000 is a tested count of idle sockets on one identity, and 2.689609 ms is the p95 for 63 readers. The Android app closes its socket 5 s after `ProcessLifecycleOwner` reports the app in the background, so in production, concurrent sockets roughly equal users with the app in the foreground.

Two different tests are needed on the A1:

- **Reproducible ARM64 rerun (available now).** Run `tests/load/stack.sh`, `tests/load/run.sh` and `tests/load/peak.sh` on the A1 as described in the load report, before the production stack starts. It repeats the same two scenarios with the same single identity and gives ARM64 CPU, RSS and latency for those shapes only.
- **Proposed distinct-user ceiling test (not implemented).** `tests/load/loadgen.go` hardcodes `UserID: 1`. A ceiling test needs a driver that seeds N users, signs a token per user, joins each one to the channel, and times delivery to a large reader set. Until that test exists and passes, treat every socket count above 5,000, and any user count, as unverified.

### Signals to watch

| Signal | Where to read it | Measured today | Act when |
|---|---|---:|---|
| Concurrent sockets | gateway-ws `GET /metrics` → `gateway_active_connections` | 5,000 idle, one identity | sustained > 4,000 (80% of tested) |
| gateway-ws memory | `docker stats` | 224.4 MiB at 5,000 idle sockets | > 300 MiB (78% of the 384 MiB cap) |
| Publish → peer p95 | rerun `tests/load` | 2.689609 ms, 63 receivers at 500 msg/s | > 20 ms (half the 40 ms SLO) |
| CPU p95 | OCI Monitoring | not measured | > 70% across 2 OCPU |
| Instance memory and network | OCI Monitoring | not measured | all three idle conditions below 20% for most of a week |
| Slow-consumer closes (4008) | gateway-ws metrics | 1, from the deliberate test | a sustained rise |
| PostgreSQL connections | `pg_stat_activity` | n/a | > 80 of `max_connections = 100` |
| JetStream file store | NATS monitoring (`:8222/jsz`, internal) | 1,344 MiB reserved of 2 GB | > 80% |
| R2 storage | Cloudflare R2 metrics | n/a | > 8 GB, or a monthly growth rate that reaches 10 GB within 3 months |
| R2 Class A / Class B | Cloudflare R2 metrics | n/a | > 800,000 / > 8,000,000 per month |
| Backup archive size | `aws s3 ls --summarize` on `daily/` | n/a | 12 × D > 2 GB |
| Resend volume | Resend dashboard | n/a | > 80 per day or > 2,400 per month |
| OCI egress | OCI Monitoring | n/a | > 8 TB/month |
| OCI spend | Billing → Budgets (24-hour soft alerts) | n/a | any alert |

### Scaling stages

**Stage 0: up to 5,000 concurrent sockets (today, ₹0 within the conditions above).** This is the tested idle configuration with the `GOMEMLIMIT=195MiB` gateway override from DEPLOYMENT step 6. Before launch, run the reproducible ARM64 rerun. It confirms the tested shapes on ARM64 but not a distinct-user ceiling.

**Stage 1: 5,000 to about 8,000 sockets on the same VM (₹0, unverified).**

- Measured per-socket cost: (224.4 − 13.52) MiB / 5,000 = **43.2 KiB per socket**, with one shared identity. Linear extrapolation reaches the current 384 MiB gateway cap at about 8,780 sockets. Distinct users with their own presence keys and direct subjects will cost more, so run the distinct-user test first.
- RAM is not the constraint. Even with every cap at its maximum, 9,984 MiB is unallocated, so raising the `gateway-ws` `mem_limit` and `GOMEMLIMIT` in the host override costs nothing. CPU on 2 OCPU is the likely limit.
- If Resend approaches 100 per day, wire Google sign-in into the Android shell. The server side is ready, and it moves logins off email for free.
- If R2 storage approaches 8 GB, set a media retention policy or lower backup retention before paying for storage.

**Stage 2: CPU-bound on 2 OCPU, or beyond about 8,000–10,000 sockets (paid).** Always Free A1 capacity is 2 OCPU per tenancy, so no free compute is left.

1. Upgrade to Pay As You Go if you have not already, and scale the A1 shape up. A1 is billed per OCPU-hour and per GB-hour above the free hours. Check Oracle's cost estimator for current rates.
2. Then split `gateway-ws` onto its own instance. The design allows several gateways, because each one subscribes to NATS channel subjects with reference counting and presence lives in Valkey, but **multiple gateways have not been tested**. Caddy would need an upstream list for `ws.jamshedpur.tech`.
3. Move PostgreSQL to its own instance once connections or I/O dominate. The `messages` table is already partitioned. Any new component, such as a connection pooler, needs approval under AGENTS.md §3.

**Third-party plans beyond the free tiers:** Resend Pro costs USD 20/month for 50,000 emails. R2 overage uses the rates in section 2. FCM stays free at any volume, and GitHub stays free while the repository is public.

## Sources

Checked 2026-12-29. Content was rephrased for compliance with licensing restrictions.

- Oracle, [Always Free Resources](https://docs.oracle.com/en-us/iaas/Content/FreeTier/freetier_topic-Always_Free_Resources.htm): A1 allotment, 200 GB block storage, 47 GB minimum boot volume, idle-reclamation criteria, Pay As You Go upgrade terms.
- Oracle, [Budgets overview](https://docs.oracle.com/en-us/iaas/Content/Billing/Concepts/budgetsoverview.htm): budgets are soft limits; alerts are evaluated every 24 hours and send email.
- Oracle, [Compute pricing](https://www.oracle.com/cloud/compute/pricing/): A1 billing per OCPU-hour and GB-hour, 1 OCPU = 1 core on A1.
- Oracle, [Networking pricing](https://www.oracle.com/cloud/networking/pricing/): first 10 TB/month of outbound data free.
- Cloudflare, [R2 pricing](https://developers.cloudflare.com/r2/pricing/): free tier, storage computed from daily peaks, rounding to the next billing unit, Class A/B operation lists (including multipart operations and 412 responses), free egress, 2027 storage price change.
- AWS, [AWS CLI S3 configuration](https://docs.aws.amazon.com/cli/latest/topic/s3-config.html): `multipart_threshold` and `multipart_chunksize` default to 8 MB.
- Resend, [Pricing](https://resend.com/pricing): Free plan at 3,000 emails/month and 100/day; Pro at USD 20/month for 50,000 with no daily limit.
- Firebase, [Pricing](https://firebase.google.com/pricing): Cloud Messaging listed as no-cost.
- Firebase, [Scale FCM](https://firebase.google.com/docs/cloud-messaging/scale-fcm): 600K HTTP v1 quota tokens per minute.
- GitHub, [Actions billing](https://docs.github.com/en/billing/concepts/product-billing/github-actions) and [Packages billing](https://docs.github.com/en/billing/concepts/product-billing/github-packages): free standard runners for public repos; free container registry storage and bandwidth.
- Message Central, [SMS OTP pricing in India](https://www.messagecentral.com/blog/sms-otp-pricing-india): ₹0.10–₹0.45 per delivered OTP.
- Fast2SMS, [OTP pricing in India](https://www.fast2sms.com/help/otp-pricing-in-india-sms-vs-whatsapp-cost-comparison/): DLT registration at ₹5,900/year incl. GST.
- Measured data: [load-report.md](qa/load-report.md), [chaos-report.md](qa/chaos-report.md), [security-report.md](qa/security-report.md), [backup-restore-report.md](qa/backup-restore-report.md).
