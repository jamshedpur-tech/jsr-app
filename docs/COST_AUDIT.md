# ₹0/month hosting cost audit

**Audit date:** 2026-12-29. Every free-tier limit below was checked against the vendor's own pricing or documentation page on that date, and the [sources](#sources) list links each one. Every usage figure is either measured in [`docs/qa/`](qa/) or derived from a hard limit in the repository (`mem_limit`, upload size caps, retention counts, rate limits). Anything not yet measured is labelled as such.

**Result: the MVP hosting bill is ₹0/month.** Every line item fits inside an Always Free or free plan, with the largest measured utilization at 3.09% of the VM's RAM. The tightest ceilings are the Resend limit of 100 emails per day and the OCI idle-reclamation policy, which this audit covers in detail.

## Line items

| # | Line item | Provider and plan | Free ceiling | MVP usage | Utilization | Cost |
|---|---|---|---|---|---:|---:|
| 1 | Compute | OCI Always Free, `VM.Standard.A1.Flex` | 1,500 OCPU-hours + 9,000 GB-hours per month, i.e. 2 OCPU / 12 GB running 24×7 | 1 instance, 2 OCPU / 12 GB | 100% of the allotment, 0 over | ₹0 |
| 2 | RAM inside the VM | (part of 1) | 12,288 MiB | **349.562 MiB** idle at 5,000 sockets, **379.999 MiB** highest sample (measured) | **2.84%–3.09%** | ₹0 |
| 3 | Block storage | OCI Always Free | 200 GB total (minimum 47 GB boot volume) | 100 GB boot volume | 50% | ₹0 |
| 4 | Outbound data | OCI | First 10 TB/month free | API + WS traffic only. Media is served by R2. Not yet measured. | n/a | ₹0 |
| 5 | DNS, TLS, edge rules | Cloudflare Free DNS; Caddy with ACME certificates | Free plan | 2 A records, R2 custom domain, 1 transform rule, 1 cache rule | n/a | ₹0 |
| 6 | Object storage | Cloudflare R2 Free (Standard class) | 10 GB-month | `jsr-media` + `jsr-backups` (at most 11 archives) | See [R2](#2-cloudflare-free--r2-free) | ₹0 |
| 7 | R2 Class A operations | R2 Free | 1,000,000/month | 1 `PutObject` per upload + about 70/month for backups | See [R2](#2-cloudflare-free--r2-free) | ₹0 |
| 8 | R2 Class B operations | R2 Free | 10,000,000/month | 1 range `GetObject` per upload verification + 1 per backup + public reads that miss the cache | See [R2](#2-cloudflare-free--r2-free) | ₹0 |
| 9 | R2 egress | R2 | Free on every plan | All media downloads | n/a | ₹0 |
| 10 | Email OTP | Resend Free | 3,000 emails/month, **100/day** | One email per new-device sign-in | See [Email OTP](#3-email-otp-resend-free-vs-sms) | ₹0 |
| 11 | Push notifications | Firebase Cloud Messaging HTTP v1 | No-cost product (Spark plan) | Offline mentions, coalesced over 2 s | n/a | ₹0 |
| 12 | Google sign-in | Google OAuth client + public signing certificates | No charge | ID token verification against cached Google certificates | n/a | ₹0 |
| 13 | CI | GitHub Actions, public repository | Standard GitHub-hosted runners are free for public repos | proto, backend, mobile, security, release workflows | n/a | ₹0 |
| 14 | Container registry | GitHub Container Registry | Container storage and bandwidth currently free | 4 `linux/arm64` images per release | n/a | ₹0 |
| | **Total** | | | | | **₹0** |

**Not hosting, and so outside the ₹0 ceiling:** the annual `jamshedpur.tech` domain renewal, the one-time Google Play developer registration, and the Apple Developer Program fee once the Phase 2 iOS app ships.

## 1. OCI Ampere A1 compute

### Allotment

Oracle's Always Free documentation grants the first 1,500 OCPU-hours and 9,000 GB-hours per month on `VM.Standard.A1.Flex`, which it equates to 2 OCPUs and 12 GB of memory. On A1, one OCPU is one Arm core. The instance must be in the tenancy's home region. Oracle's compute pricing page still cites the older 3,000 OCPU-hour and 18,000 GB-hour allowance. This audit plans to the lower figure from the Always Free page.

### RAM headroom, measured

Source: [load-report.md](qa/load-report.md), from `docker stats` on Linux x86-64 with 5,000 idle WebSocket sockets, using the tuned gateway setting (`GOMEMLIMIT=195MiB`). Caddy was not part of the measured stack.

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

The measured 350–380 MiB (349.562–379.999 MiB) against 12,288 MiB means every measured configuration uses **less than 4%** of RAM. Docker enforces each `mem_limit` as a cgroup cap, so even with every container at its cap the stack cannot exceed 18.75% (2,304 MiB). That leaves at least 9,984 MiB for the OS, Docker and page cache. The gateway RSS gate also passed: 223,731,712 bytes against a 250,000,000-byte limit, which is 89.5% of the gate.

**Caveat.** These numbers come from x86-64 loopback runs with one user identity across all sockets. Re-measure on the A1 (see [DEPLOYMENT.md step 7.4](DEPLOYMENT.md#7-launch-the-stack)).

### CPU

**Not yet measured.** The fan-out test delivered 472,500 timed messages in 15 s, about 31,500 deliveries per second, with a p95 of 2.689609 ms. That ran on 4 x86-64 vCPUs shared with the load generator. The A1 has 2 Arm cores, so CPU is the first resource to validate on the target.

### Storage

The 100 GB boot volume holds the OS, Docker images (distroless static Go binaries plus Alpine-based Postgres, NATS, Valkey and Caddy), PostgreSQL data, and JetStream. JetStream is capped at `max_file_store: 2GB`, of which the three streams reserve 1,344 MiB. Another 100 GB of free block storage is available if needed.

### Network

OCI includes the first 10 TB of outbound data per month, about 333 GB per day or a 30.9 Mbit/s sustained average. Only API and WebSocket traffic leaves the VM. Images and other media go from R2 to the client and never cross OCI egress.

### OCI idle-reclamation risk

Oracle may reclaim an Always Free instance that is idle over 7 days. The instance counts as idle when all three of these hold:

- the 95th percentile of CPU utilization is under 20%;
- network utilization is under 20%;
- memory utilization is under 20% (applies to A1 shapes).

The stack's efficiency works against it here. At 2.84%–3.09% of RAM, the memory condition is always met, and an MVP with light traffic will probably meet the CPU and network conditions too. Mitigations:

1. **Upgrade the tenancy to Pay As You Go.** Oracle states that Always Free resources stay free after the upgrade and that charges apply only above the Always Free limits. The reclamation clause is written for Always Free instances. Confirm the current terms before relying on this.
2. **Guard against accidental charges.** Create a budget alert at USD 1 (DEPLOYMENT step 2) and a compartment quota that caps A1 at 2 OCPU / 12 GB, so nothing billable can be launched by mistake.
3. Keep the nightly backups (DEPLOYMENT step 8). If the instance is ever reclaimed, recovery is the [full host loss](DEPLOYMENT.md#94-full-host-loss) procedure, with an RPO of up to 24 hours.

Do not generate synthetic load to stay above the thresholds.

## 2. Cloudflare Free + R2 Free

The Cloudflare Free plan covers DNS for `jamshedpur.tech`, the R2 custom domain `media.jamshedpur.tech`, and the response-header and cache rules in DEPLOYMENT step 4.3. TLS for `api.` and `ws.` is issued by Caddy through ACME at no cost.

R2's free tier applies to the **Standard** storage class only, and both buckets use Standard. R2 bills above the free tier automatically, so watch **R2 → Metrics**.

| R2 meter | Free per month | What consumes it | Capacity inside the free tier |
|---|---:|---|---|
| Storage | 10 GB-month | `jsr-media`: chat images capped at 2 MiB each (the client re-encodes to WebP Q78 at a 1280 px long edge) and avatars capped at 256 KiB. `jsr-backups`: at most 11 archives (7 daily + 4 weekly). | Worst case of about 4,700 maximum-size chat images, minus 11 × the compressed dump size |
| Class A | 1,000,000 | `PutObject` once per upload. Backups: 1 `PutObject` + 1 `ListObjectsV2` per night, 2 more on Sundays, about 70/month. CORS and lifecycle setup is one-time. | About 999,900 uploads/month, roughly 33,000 per day |
| Class B | 10,000,000 | media-worker's 512-byte range `GetObject` per upload, the backup round-trip `GetObject`, and public reads that miss the Cloudflare cache | About 333,000 uncached reads per day |
| Free operations | unlimited | `DeleteObject` from the orphan reaper (rows over 1 hour old), the verifier deleting spoofed files, backup pruning, and `AbortMultipartUpload` from the 1-day lifecycle rule | n/a |
| Egress | free | Every media download through `media.jamshedpur.tech` | n/a |

Several mechanisms keep storage flat. Spoofed uploads are deleted by the verifier: the security suite saw the row and the object removed for 14 spoof variants. Abandoned presigns are removed by the reaper, and backups are pruned only after a verified upload.

If a meter is exceeded, R2 rounds usage up to the next billing unit. Published rates: Standard storage at USD 0.015/GB-month for subscriptions started before 2027-01-01 (until 2027-03-15), then USD 0.0185/GB-month; Class A at USD 4.50 per million; Class B at USD 0.36 per million; egress stays free.

## 3. Email OTP: Resend Free vs SMS

Resend Free allows **3,000 emails per month with a cap of 100 per day**. `core-api` keeps OTP volume inside that cap with four limits:

- one request per email address every 60 s;
- per IP, a burst of 5 requests, then 1 every 30 s;
- at most 10 codes per mailbox per day;
- 5 wrong attempts burn the code. The security suite verified this.

An OTP email is only needed when signing in on a new device. Sessions continue through rotating refresh tokens.

The SMS alternative is common in India but costs money from the first message:

| | Resend Free email OTP | Indian SMS OTP (DLT route) |
|---|---:|---:|
| Per OTP | ₹0 (within 3,000/month) | ₹0.10–₹0.45 per delivered OTP |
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

The measured ceiling is **5,000 concurrent WebSocket sockets**. The Android app closes its socket 5 s after `ProcessLifecycleOwner` reports the app in the background, so concurrent sockets equal the number of users with the app in the foreground right now. Registered and daily users can be many times larger. The fan-out SLO and RAM numbers above apply to concurrent sockets.

### Signals to watch

| Signal | Where to read it | Measured today | Act when |
|---|---|---:|---|
| Concurrent sockets | gateway-ws `GET /metrics` → `gateway_active_connections` | 5,000 tested | sustained > 4,000 (80% of tested) |
| gateway-ws memory | `docker stats` | 224.4 MiB at 5,000 sockets | > 300 MiB (78% of the 384 MiB cap) |
| Publish → peer p95 | rerun `tests/load` | 2.689609 ms at 500 msg/s | > 20 ms (half the 40 ms SLO) |
| CPU p95 | OCI Monitoring | not measured | > 70% across 2 OCPU |
| Slow-consumer closes (4008) | gateway-ws metrics | 1, from the deliberate test | a sustained rise |
| PostgreSQL connections | `pg_stat_activity` | n/a | > 80 of `max_connections = 100` |
| JetStream file store | NATS monitoring (`:8222/jsz`, internal) | 1,344 MiB reserved of 2 GB | > 80% |
| R2 storage / Class A / Class B | Cloudflare R2 metrics | n/a | > 8 GB / > 800,000 / > 8,000,000 per month |
| Resend volume | Resend dashboard | n/a | > 80 per day or > 2,400 per month |
| OCI egress | OCI Monitoring | n/a | > 8 TB/month |

### Scaling stages

**Stage 0: up to 5,000 concurrent sockets (today, ₹0).** This is the measured configuration with the `GOMEMLIMIT=195MiB` gateway override from DEPLOYMENT step 6. Before launch, repeat `tests/load` on the A1 with distinct users to confirm CPU and memory on ARM64.

**Stage 1: 5,000 to about 8,000 sockets on the same VM (₹0).**

- Measured per-socket cost: (224.4 − 13.52) MiB / 5,000 = **43.2 KiB per socket**, with one shared identity. Linear extrapolation reaches the current 384 MiB gateway cap at about 8,780 sockets. Distinct users with their own presence keys and direct subjects will cost more, so re-measure first.
- RAM is not the constraint. Even with every cap at its maximum, 9,984 MiB is unallocated, so raising the `gateway-ws` `mem_limit` and `GOMEMLIMIT` in the host override costs nothing. CPU on 2 OCPU is the likely limit.
- If Resend approaches 100 per day, wire Google sign-in into the Android shell. The server side is ready, and it moves logins off email for free.
- If R2 storage approaches 8 GB, lower backup retention or review the media size caps before paying for storage.

**Stage 2: CPU-bound on 2 OCPU, or beyond about 8,000–10,000 sockets (paid).** Always Free A1 capacity is 2 OCPU per tenancy, so no free compute is left.

1. Upgrade to Pay As You Go if you have not already, and scale the A1 shape up. A1 is billed per OCPU-hour and per GB-hour above the free hours. Check Oracle's cost estimator for current rates.
2. Then split `gateway-ws` onto its own instance. The design allows several gateways, because each one subscribes to NATS channel subjects with reference counting and presence lives in Valkey, but **multiple gateways have not been tested**. Caddy would need an upstream list for `ws.jamshedpur.tech`.
3. Move PostgreSQL to its own instance once connections or I/O dominate. The `messages` table is already partitioned. Any new component, such as a connection pooler, needs approval under AGENTS.md §3.

**Third-party plans beyond the free tiers:** Resend Pro costs USD 20/month for 50,000 emails. R2 overage uses the rates in section 2. FCM stays free at any volume, and GitHub stays free while the repository is public.

## Sources

Checked 2026-12-29. Content was rephrased for compliance with licensing restrictions.

- Oracle, [Always Free Resources](https://docs.oracle.com/en-us/iaas/Content/FreeTier/freetier_topic-Always_Free_Resources.htm): A1 allotment, 200 GB block storage, 47 GB minimum boot volume, idle-reclamation criteria, Pay As You Go upgrade terms.
- Oracle, [Compute pricing](https://www.oracle.com/cloud/compute/pricing/): A1 billing per OCPU-hour and GB-hour, 1 OCPU = 1 core on A1.
- Oracle, [Networking pricing](https://www.oracle.com/cloud/networking/pricing/): first 10 TB/month of outbound data free.
- Cloudflare, [R2 pricing](https://developers.cloudflare.com/r2/pricing/): free tier, Class A/B operation lists, free egress, 2027 storage price change.
- Resend, [Pricing](https://resend.com/pricing): Free plan at 3,000 emails/month and 100/day; Pro at USD 20/month for 50,000.
- Firebase, [Pricing](https://firebase.google.com/pricing): Cloud Messaging listed as no-cost.
- Firebase, [Scale FCM](https://firebase.google.com/docs/cloud-messaging/scale-fcm): 600K HTTP v1 quota tokens per minute.
- GitHub, [Actions billing](https://docs.github.com/en/billing/concepts/product-billing/github-actions) and [Packages billing](https://docs.github.com/en/billing/concepts/product-billing/github-packages): free standard runners for public repos; free container registry storage and bandwidth.
- Message Central, [SMS OTP pricing in India](https://www.messagecentral.com/blog/sms-otp-pricing-india): ₹0.10–₹0.45 per delivered OTP.
- Fast2SMS, [OTP pricing in India](https://www.fast2sms.com/help/otp-pricing-in-india-sms-vs-whatsapp-cost-comparison/): DLT registration at ₹5,900/year incl. GST.
- Measured data: [load-report.md](qa/load-report.md), [chaos-report.md](qa/chaos-report.md), [security-report.md](qa/security-report.md), [backup-restore-report.md](qa/backup-restore-report.md).
