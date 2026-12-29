# Production deployment runbook

This runbook takes jamshedpur.tech from an empty Oracle Cloud tenancy to a running production stack with nightly encrypted backups and a tested restore procedure. The hosting bill stays at ₹0 only while aggregate usage stays inside every free tier. [COST_AUDIT.md](COST_AUDIT.md) lists those conditions line by line. Media delivery is **not** go-live ready. [Known gaps](#11-known-gaps-before-go-live) 9 and 10 explain why.

| Target | Value |
|---|---|
| Host | OCI Always Free `VM.Standard.A1.Flex`, 2 OCPU / 12 GB RAM, Oracle Linux 9.8 `aarch64` |
| Edge | Caddy 2 on TCP 80/443 and UDP 443 (HTTP/3), automatic ACME certificates |
| Public names | `api.jamshedpur.tech` (core-api, plus media-worker under `/v1/media/*`), `ws.jamshedpur.tech` (gateway-ws), `media.jamshedpur.tech` (R2 public delivery) |
| Object storage | Cloudflare R2: `jsr-media` (uploads) and `jsr-backups` (encrypted dumps) |
| Providers | Google OAuth (ID token verification), Resend (Email OTP), Firebase Cloud Messaging HTTP v1 |
| Images | `linux/arm64` images on GHCR, built by `.github/workflows/release.yml` |

Commands prefixed with `#` run as root on the VM, which you can get with `sudo -i`. Commands prefixed with `$` run on your workstation.

**Keep secrets out of the checkout.** Never commit anything produced in this runbook. Do not rely on the repository to catch mistakes:

- `.gitignore` ignores `.env`, `*.pem`, `*.key`, `*.age`, keystores, `google-services.json` and `firebase-adminsdk*.json`. It does **not** ignore `*.agekey` or a service-account JSON saved under any other name.
- The `security` workflow scans only files that are already tracked, and only after a push. In a public repository that is too late. Its filename rules do not cover `*.age` or `*.agekey`, and no content rule matches an age identity (`AGE-SECRET-KEY-1...`).

Generate and download every secret into a private directory outside any git checkout, and keep it there until it goes into your password manager:

```bash
$ install -d -m 0700 ~/.jsr-secrets
```

## Contents

1. [Accounts and workstation tools](#1-accounts-and-workstation-tools)
2. [Create the A1 instance](#2-create-the-a1-instance)
3. [Provision the host](#3-provision-the-host)
4. [DNS and Cloudflare R2](#4-dns-and-cloudflare-r2)
5. [Production secrets](#5-production-secrets)
6. [Host override file](#6-host-override-file)
7. [Launch the stack](#7-launch-the-stack)
8. [Nightly encrypted backups](#8-nightly-encrypted-backups)
9. [Restore procedure](#9-restore-procedure)
10. [Upgrades and rollback](#10-upgrades-and-rollback)
11. [Known gaps before go-live](#11-known-gaps-before-go-live)

## 1. Accounts and workstation tools

Create these accounts. Each has a free tier that covers the MVP within the usage limits in [COST_AUDIT.md](COST_AUDIT.md).

- Oracle Cloud (Always Free tenancy). Note your **home region**, because Always Free compute must be created there.
- Cloudflare (Free plan) with the `jamshedpur.tech` zone active, and R2 enabled on the account.
- Resend (Free plan).
- Google Cloud project for the OAuth client, and a Firebase project on the Spark plan. These can be the same project.
- GitHub access to `jamshedpur-tech/jsr-app` for release tags.

Workstation tools: `git`, `ssh`, `openssl`, `age` 1.2+, `zstd`, `jq`, AWS CLI v2, and Docker Engine with the Compose plugin v2.24 or later. The monthly restore drill in 9.1 needs `age`, `zstd`, AWS CLI and Docker.

## 2. Create the A1 instance

In the OCI Console go to **Compute → Instances → Create instance**:

1. **Image:** Oracle Linux 9 (the `aarch64` build, 9.8 at the time of writing). `oci-provision.sh` refuses anything other than Oracle Linux 9 on `aarch64`.
2. **Shape:** Ampere → `VM.Standard.A1.Flex`, **2 OCPU, 12 GB memory**. Check that the console marks the shape as *Always Free-eligible*. If you see "out of host capacity", try another availability domain or retry later.
3. **Networking:** a VCN with a public subnet and a public IPv4 address. Note the IP.
4. **Boot volume:** 100 GB. The tenancy's Always Free block storage is 200 GB in total, and the minimum boot volume is 47 GB.
5. **SSH key:** upload your public key.

Next, set the subnet's **Security List** or an **NSG** on the VNIC so ingress allows only these:

| Protocol | Port | Source | Purpose |
|---|---|---|---|
| TCP | 80 | `0.0.0.0/0` | ACME HTTP-01 and redirect to HTTPS |
| TCP | 443 | `0.0.0.0/0` | HTTPS and WSS |
| UDP | 443 | `0.0.0.0/0` | HTTP/3 (QUIC) |
| TCP | 22 | your admin IP `/32` only | SSH. Alternatively use OCI Bastion and allow no public SSH at all. |

Postgres, NATS, Valkey and the service ports are never published. They live on the Compose `jsr_internal` network, which has `internal: true`.

Finally, go to **Billing → Budgets** and create a budget with an alert at a small amount, for example USD 1. OCI budgets are soft limits. Alerts are evaluated once every 24 hours and only send email. They do not stop resources or block charges, so a charge can run for up to a day before you hear about it. See [COST_AUDIT.md](COST_AUDIT.md#oci-idle-reclamation-risk) for what budgets, quotas and the Pay As You Go upgrade can and cannot prevent.

## 3. Provision the host

### 3.1 Publish the release tag

The VM checks out a release tag, so publish it first. From a clean, up-to-date `main` on your workstation:

```bash
$ git tag -a v1.0.0 -m "jamshedpur.tech v1.0.0"
$ git push origin v1.0.0
$ gh run list --workflow release.yml --limit 1        # wait for "completed success"
```

`release.yml` builds `linux/arm64` images for the four services and pushes `ghcr.io/jamshedpur-tech/jsr-<service>:<tag>` and `:latest`. In **GitHub → Packages**, set each `jsr-*` container package to **Public** so the VM can pull it anonymously without a stored token.

### 3.2 Clone and provision

```bash
$ ssh opc@<PUBLIC_IP>
# dnf install -y git
# git clone https://github.com/jamshedpur-tech/jsr-app.git /opt/jsr
# cd /opt/jsr && git checkout v1.0.0                 # the tag from 3.1
# infra/scripts/oci-provision.sh
```

`infra/scripts/oci-provision.sh` is idempotent. It:

- checks that it is running as root on Oracle Linux 9 `aarch64`;
- installs `firewalld`, `dnf-plugins-core` and `zstd`, then opens 80/tcp, 443/tcp and 443/udp in the default zone (override with `FIREWALL_ZONE=<zone>`) and leaves your SSH rules alone;
- installs `infra/sysctl/99-jsr-ws.conf` for WebSocket scale (`fs.file-max = 2097152`, `somaxconn = 65535`, wider ephemeral port range, 16 MiB socket buffers);
- installs Docker CE, Buildx and the Compose plugin from the Docker RHEL repository, then prints `docker compose version`;
- creates `/etc/jsr` (mode 0700) and installs and enables `jsr-backup.service` plus `jsr-backup.timer` (02:15 UTC daily, `Persistent=true`). The service is skipped until `/etc/jsr/backup.env` exists.

It does **not** install `age` or AWS CLI. Step 8.2 does.

Verify the result:

```bash
# docker compose version
# firewall-cmd --list-ports            # 80/tcp 443/tcp 443/udp
# sysctl net.core.somaxconn            # 65535
# systemctl list-timers jsr-backup.timer
```

## 4. DNS and Cloudflare R2

### 4.1 DNS records

In **Cloudflare → DNS** for `jamshedpur.tech`:

| Type | Name | Content | Proxy status |
|---|---|---|---|
| A | `api` | `<PUBLIC_IP>` | **DNS only** (grey cloud) |
| A | `ws` | `<PUBLIC_IP>` | **DNS only** (grey cloud) |
| R2 custom domain | `media` | created by R2 in 4.3 | Proxied (managed by R2) |
| Resend records | as shown in 5.4 | as shown | DNS only |

Keep `api` and `ws` **DNS only**:

- `core-api` derives the client IP for rate limiting from the last `X-Forwarded-For` hop, which Caddy appends. If Cloudflare proxied the traffic, every user would share Cloudflare edge IPs and therefore the same rate-limit buckets. Those buckets are a burst of 120 plus 1 token per 50 ms per IP, and for OTP requests a burst of 5 plus 1 per 30 s per IP.
- Caddy obtains certificates itself through ACME HTTP-01 and TLS-ALPN-01. Both need to reach the origin directly.
- HTTP/3 (UDP 443) reaches Caddy end-to-end only without the proxy.

Wait until `dig +short api.jamshedpur.tech` and `dig +short ws.jamshedpur.tech` both return the VM's IP before you launch Caddy in step 7.

### 4.2 Buckets

In **R2 → Create bucket**, create `jsr-media` and `jsr-backups` with location hint **Asia-Pacific (APAC)** and the **Standard** storage class. The R2 free tier applies only to Standard. Do not enable the `r2.dev` public URL on either bucket.

### 4.3 Public delivery for `jsr-media`

Go to **R2 → jsr-media → Settings → Custom Domains → Connect domain** and enter `media.jamshedpur.tech`. Leave `jsr-backups` private.

Two optional Free-plan rules for `media.jamshedpur.tech`:

- **Rules → Transform Rules → Modify response header:** set `X-Content-Type-Options: nosniff`. Security finding F6 recommends serving media from an isolated origin with `nosniff`, because the magic-byte check validates file signatures only.
- **Rules → Cache Rules:** mark the hostname *Eligible for cache*. Edge cache hits do not count as R2 Class B reads.

### 4.4 API tokens

Under **R2 → Manage R2 API tokens**, create two **Object Read & Write** tokens, each scoped to a single bucket:

| Token | Bucket | Used by | Stored in |
|---|---|---|---|
| `jsr-media-rw` | `jsr-media` | media-worker | `infra/.env` (`R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`) |
| `jsr-backups-rw` | `jsr-backups` | backup timer and restore | `/etc/jsr/backup.env` and your password manager |

Keeping the tokens separate means the Go containers can never read or delete backups. `r2-common.sh` comments on this design.

### 4.5 CORS and lifecycle rules

The native Android client does not need CORS. Configure it anyway so a future web client is restricted to trusted origins. The lifecycle rule aborts incomplete multipart uploads after one day on both buckets. Setting bucket configuration requires an **Admin Read & Write** R2 token. Create a temporary one, run the following from your workstation, then delete the token.

```bash
$ export AWS_ACCESS_KEY_ID=<admin-key> AWS_SECRET_ACCESS_KEY=<admin-secret>
$ export AWS_DEFAULT_REGION=auto AWS_REQUEST_CHECKSUM_CALCULATION=when_required
$ R2=https://<ACCOUNT_ID>.r2.cloudflarestorage.com

$ cat > cors.json <<'JSON'
{"CORSRules":[{"AllowedOrigins":["https://jamshedpur.tech"],
  "AllowedMethods":["PUT"],
  "AllowedHeaders":["Content-Type","If-None-Match"],
  "MaxAgeSeconds":3600}]}
JSON
$ cat > lifecycle.json <<'JSON'
{"Rules":[{"ID":"abort-incomplete-multipart","Status":"Enabled","Filter":{"Prefix":""},
  "AbortIncompleteMultipartUpload":{"DaysAfterInitiation":1}}]}
JSON

$ aws --endpoint-url "$R2" s3api put-bucket-cors --bucket jsr-media --cors-configuration file://cors.json
$ for b in jsr-media jsr-backups; do
    aws --endpoint-url "$R2" s3api put-bucket-lifecycle-configuration \
      --bucket "$b" --lifecycle-configuration file://lifecycle.json
  done
$ aws --endpoint-url "$R2" s3api get-bucket-cors --bucket jsr-media
$ rm cors.json lifecycle.json
$ unset AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
```

The presigned PUT signs `Content-Type`, `Content-Length` and `If-None-Match: *`. That is why `If-None-Match` must be an allowed header. Do **not** add an expiry rule to `jsr-backups`. `backup-r2.sh` prunes its own `daily/` and `weekly/` objects (7 daily, 4 weekly), and only after a verified upload.

## 5. Production secrets

All runtime settings live in `/opt/jsr/infra/.env`, which Compose reads from the directory of the first `-f` file. Create it with mode 0600:

```bash
# install -m 0600 /opt/jsr/infra/.env.example /opt/jsr/infra/.env
```

Fill in each block below, then store a copy of the finished file in your password manager. Losing it means rotating every credential.

### 5.1 Database password and image tag

```bash
# openssl rand -hex 32     # -> POSTGRES_PASSWORD (hex is safe inside DATABASE_URL)
```

Set `IMAGE_TAG` to the release tag from 3.1, for example `v1.0.0`. Never use `latest` in production. Leave `IMAGE_PREFIX` as is, because the override file in step 6 sets the exact image names.

### 5.2 PASETO v4.public Ed25519 keypair

Generate the keypair on the VM and leave no key file behind:

```bash
# umask 077; d=$(mktemp -d)
# openssl genpkey -algorithm ed25519 -out "$d/paseto.pem"
# hex() { od -An -tx1 -v | tr -d ' \n'; }
# seed=$(openssl pkey -in "$d/paseto.pem" -outform DER | tail -c 32 | hex)
# pub=$(openssl pkey -in "$d/paseto.pem" -pubout -outform DER | tail -c 32 | hex)
# printf 'PASETO_PRIVATE_KEY=%s%s\nPASETO_PUBLIC_KEY=%s\n' "$seed" "$pub" "$pub"
# shred -u "$d/paseto.pem"; rmdir "$d"; unset seed pub
```

Paste both lines into `.env`. `PASETO_PRIVATE_KEY` is the 64-byte `seed || public key` in hex (128 hex characters). `pkg/auth.NewSignerFromHex` also accepts the bare 32-byte seed. `PASETO_PUBLIC_KEY` is 32 bytes in hex. `core-api` signs with the private key. `core-api`, `gateway-ws` and `media-worker` verify with the public key. **Never reuse the zero-seed key from `docker-compose.dev.yml`.**

Access tokens live 15 minutes and refresh tokens are opaque database rows. Rotating the keypair therefore costs each client at most one token refresh.

### 5.3 Google OAuth

1. In the Google Cloud Console, configure the **OAuth consent screen**: External, app name "jamshedpur.tech", and a support email.
2. Go to **Credentials → Create credentials → OAuth client ID → Web application**. Put its client ID in `GOOGLE_CLIENT_ID`. `core-api` accepts a Google ID token only when the token's `aud` equals this value. It fetches signing keys only from `https://www.googleapis.com/oauth2/v1/certs`.
3. Also create an **Android** OAuth client for package `tech.jamshedpur.app` with the SHA-1 of your release signing certificate. Credential Manager needs it once the Android shell wires Google sign-in (see [known gaps](#11-known-gaps-before-go-live)).

In production `core-api` rejects `dev:<email>:<name>` tokens with 401. The security suite verifies this.

### 5.4 Resend Email OTP

1. In **Resend → Domains → Add domain**, enter `jamshedpur.tech` or a sending subdomain. Add the DKIM, SPF and MX records Resend displays to Cloudflare DNS as **DNS only**, then wait for the domain to show *Verified*.
2. In **API Keys → Create**, choose **Sending access** restricted to that domain. Put the key in `RESEND_API_KEY`.
3. Set `OTP_FROM=otp@jamshedpur.tech`, or another address on the verified domain. `core-api` refuses to start if `RESEND_API_KEY` is set without a sender address.

With `APP_ENV=production`, OTP responses never include `dev_otp_hint`. The security suite confirmed that the only egress during the OTP flow was `api.resend.com:443`.

The Resend Free plan sends at most 100 emails per day and 3,000 per month. `core-api` limits each mailbox and each IP, but it has no app-wide cap. Requests for 101 distinct mailboxes in one day are enough to exhaust the daily quota. After that every new OTP request returns 503 until Resend's daily window resets. Existing sessions keep working through refresh tokens. See [COST_AUDIT.md §3](COST_AUDIT.md#3-email-otp-resend-free-vs-sms) for the login plan.

### 5.5 Firebase Cloud Messaging

**Server (`notify-worker`):**

1. In **Firebase console → Project settings → Cloud Messaging**, confirm that *Firebase Cloud Messaging API (V1)* is enabled.
2. In **Project settings → Service accounts → Generate new private key**, download the JSON. Move it out of your downloads folder into the private directory straight away:

   ```bash
   $ mv ~/Downloads/<project-id>-*.json ~/.jsr-secrets/service-account.json
   $ chmod 600 ~/.jsr-secrets/service-account.json
   ```

3. Convert the file to one line and paste it single-quoted into `.env`, then delete the file:

   ```bash
   $ printf "FCM_CREDENTIALS_JSON='%s'\n" "$(jq -c . ~/.jsr-secrets/service-account.json)"
   $ shred -u ~/.jsr-secrets/service-account.json
   ```

4. Set `FCM_PROJECT_ID` to the Firebase project ID. If it is unset, the worker reads `project_id` from the key. If `FCM_CREDENTIALS_JSON` is empty, the worker falls back to the log-only sender and no pushes are delivered.

**Android app (`google-services.json`):**

1. In **Project settings → Your apps → Add app → Android**, use package `tech.jamshedpur.app` and download `google-services.json`.
2. Place it at `mobile/androidApp/google-services.json` on the machine that builds the release. The file is gitignored, and the Google Services Gradle plugin is applied only when it exists. Without it the app runs with push disabled.

### 5.6 R2 settings for media-worker

```dotenv
R2_ENDPOINT=https://<ACCOUNT_ID>.r2.cloudflarestorage.com
R2_ACCESS_KEY_ID=<jsr-media-rw key>
R2_SECRET_ACCESS_KEY=<jsr-media-rw secret>
```

The bucket is fixed to `jsr-media` in Compose. Path-style addressing (the default) and the `auto` region work with R2.

Check that no required value is empty:

```bash
# for k in POSTGRES_PASSWORD IMAGE_TAG PASETO_PUBLIC_KEY PASETO_PRIVATE_KEY GOOGLE_CLIENT_ID \
    RESEND_API_KEY OTP_FROM R2_ENDPOINT R2_ACCESS_KEY_ID R2_SECRET_ACCESS_KEY FCM_CREDENTIALS_JSON; do
    grep -qE "^$k=.+" /opt/jsr/infra/.env || echo "missing or empty: $k"
  done
```

## 6. Host override file

`infra/docker-compose.yml` needs three host-specific adjustments that the repository does not yet carry (see [known gaps](#11-known-gaps-before-go-live)). Keep them in a root-only file outside the checkout:

```bash
# install -m 0600 /dev/null /etc/jsr/compose.override.yml
# cat > /etc/jsr/compose.override.yml <<'YAML'
services:
  # release.yml publishes ghcr.io/jamshedpur-tech/jsr-<service>.
  core-api:
    image: ghcr.io/jamshedpur-tech/jsr-core-api:${IMAGE_TAG}
  gateway-ws:
    image: ghcr.io/jamshedpur-tech/jsr-gateway-ws:${IMAGE_TAG}
    environment:
      # The tested setting: 218,488 kB RSS at 5,000 sockets. 320MiB measured 280,920 kB and failed the gate.
      GOMEMLIMIT: 195MiB
  media-worker:
    image: ghcr.io/jamshedpur-tech/jsr-media-worker:${IMAGE_TAG}
    environment:
      # Sets public_url in presign responses only. Peers still build image URLs from the app's MEDIA_BASE_URL (gap 10).
      R2_PUBLIC_BASE_URL: https://media.jamshedpur.tech
  notify-worker:
    image: ghcr.io/jamshedpur-tech/jsr-notify-worker:${IMAGE_TAG}
YAML
```

Define the Compose command once per shell:

```bash
# jsr() { docker compose -f /opt/jsr/infra/docker-compose.yml -f /etc/jsr/compose.override.yml "$@"; }
# jsr config --quiet && echo "compose config OK"
```

`${IMAGE_TAG}` resolves from `infra/.env`. The project name stays `jsr`, so `backup-r2.sh` and `restore-r2.sh` find the same `postgres` container even though they invoke Compose with the base file only. The `GOMEMLIMIT` override trades some extra GC CPU for lower RSS. `mem_limit: 384m` is unchanged.

## 7. Launch the stack

1. **Confirm the release images.** The tag from 3.1 must have a successful `release.yml` run, and the four `jsr-*` packages must be public.

2. **Pull and start.**

   ```bash
   # cd /opt/jsr
   # jsr pull
   # jsr up -d
   # jsr ps          # every service "healthy"; caddy "running"
   ```

   Postgres, NATS and Valkey start first. The four Go services wait for them to become healthy, and `core-api` applies its embedded Goose migrations on startup. Caddy requests certificates for `api.` and `ws.jamshedpur.tech` on first start. Check with `jsr logs caddy | grep -i certificate`.

3. **Smoke-test from your workstation.**

   ```bash
   $ curl -fsS https://api.jamshedpur.tech/readyz                                            # postgres, nats, valkey OK
   $ curl -s -o /dev/null -w '%{http_code}\n' https://api.jamshedpur.tech/v1/bootstrap         # 401 + WWW-Authenticate
   $ curl -fsS https://ws.jamshedpur.tech/healthz                                            # ok
   $ curl -sI https://api.jamshedpur.tech/readyz | grep -i strict-transport                  # HSTS from Caddy
   ```

   Then sign in on a release build with Email OTP. Confirm that the code arrives by email and that the response carries no `dev_otp_hint`. Send a text message between two devices signed in as different users.

4. **Check media, and expect it to fail today.** Media has two separate milestones, and only the second one means media works:

   - **Presign success.** `POST /v1/media/presign` returns 200 and R2 accepts the PUT. This proves the access token, the R2 credentials and the signed headers. It does not prove that anyone can read the image later.
   - **Verified, durable peer read.** This is the go-live criterion. The `media_objects` row has `verified = t`, and a second device signed in as a different user loads the image from `https://media.jamshedpur.tech/<object_key>` more than one hour after the upload, after the reaper has had a chance to run.

   After attaching an image, check the row on the VM:

   ```bash
   # jsr exec -T postgres psql -X -U jsr -d jsr -c \
       "SELECT object_key, verified, created_at FROM media_objects ORDER BY created_at DESC LIMIT 5"
   ```

   With the current code the row stays `verified = f`, because no production component publishes `jsr.media.verify` ([gap 9](#11-known-gaps-before-go-live)). The reaper sweeps every 10 minutes and deletes unverified rows older than one hour, together with their R2 objects. Peer devices also request `https://api.jamshedpur.tech/<object_key>` instead of the `media.` host, and Caddy sends that path to `core-api`, which has no route for it ([gap 10](#11-known-gaps-before-go-live)). Do not launch image attachments until both gaps are fixed and this check passes.

5. **Record a baseline.** Run `docker stats --no-stream` and keep the output. Also note the instance's `MemoryUtilization` and `CpuUtilization` from **OCI Console → Instance → Metrics**, because Oracle's idle-reclamation check uses instance metrics, not container totals. The load report measured 349.562 MiB for the seven non-Caddy containers at 5,000 idle sockets, on x86-64. This is the first ARM64 measurement, so note it in `docs/qa/` in a follow-up PR.

## 8. Nightly encrypted backups

`infra/scripts/backup-r2.sh` streams `pg_dump -Fc` from the Postgres container through `zstd -T0 -9` and `age -r <recipient>`. It uploads the archive to `s3://jsr-backups/daily/YYYY-MM-DD.dump.zst.age`, downloads it again and compares SHA-256, and only then prunes to the newest 7 daily archives. On Sundays it also publishes `weekly/`, keeping 4. A run on a given UTC day overwrites that day's archive. Backups cover the `jsr` database. They exclude cluster roles and R2 media objects.

Each upload leaves the VM, so it counts as OCI outbound data. AWS CLI splits archives larger than 8 MiB into 8 MiB multipart parts, and each part is an R2 Class A operation. [COST_AUDIT.md §2](COST_AUDIT.md#2-cloudflare-free--r2-free) budgets both.

### 8.1 Create the age identity offline

Run this on your workstation, never on the VM, in the private directory from the top of this runbook:

```bash
$ install -d -m 0700 ~/.jsr-secrets
$ (umask 077 && age-keygen -o ~/.jsr-secrets/jsr-backup.agekey)      # prints "Public key: age1..."
$ chmod 600 ~/.jsr-secrets/jsr-backup.agekey
$ ls -ld ~/.jsr-secrets ~/.jsr-secrets/jsr-backup.agekey               # drwx------ and -rw-------
```

Never create or copy the identity inside a git checkout. Neither `.gitignore` nor the `security` workflow recognizes `*.agekey` files or age identity contents. Store a copy of `jsr-backup.agekey` in your password manager or on offline media. Without it, no backup can be decrypted. Only the `age1...` recipient goes to the VM. You can print it again with `age-keygen -y ~/.jsr-secrets/jsr-backup.agekey`.

### 8.2 Install the backup tools on the VM

```bash
# dnf install -y oracle-epel-release-el9 && dnf install -y age unzip
# curl -fsSLo /tmp/awscliv2.zip https://awscli.amazonaws.com/awscli-exe-linux-aarch64.zip
# unzip -q /tmp/awscliv2.zip -d /tmp && /tmp/aws/install && rm -rf /tmp/aws /tmp/awscliv2.zip
# age --version && aws --version && zstd --version
```

If `age` is not available from EPEL, install the `linux-arm64` release binary from <https://github.com/FiloSottile/age/releases> into `/usr/local/bin`. Both `backup-r2.sh` and `restore-r2.sh` need these tools.

### 8.3 Configure and run once

```bash
# install -m 0600 /dev/null /etc/jsr/backup.env
# cat > /etc/jsr/backup.env <<'ENV'
BACKUP_ENDPOINT=https://<ACCOUNT_ID>.r2.cloudflarestorage.com
AWS_DEFAULT_REGION=auto
AWS_ACCESS_KEY_ID=<jsr-backups-rw key>
AWS_SECRET_ACCESS_KEY=<jsr-backups-rw secret>
AGE_PUBLIC_KEY=age1...
ENV
# systemctl start jsr-backup.service
# journalctl -u jsr-backup.service -n 20 --no-pager
```

A successful run logs `Verified s3://jsr-backups/daily/<date>.dump.zst.age (<sha256>  -)`. A digest mismatch exits nonzero, and the script deletes nothing. Record the archive size for the R2 budget with `aws --endpoint-url "$BACKUP_ENDPOINT" s3 ls --summarize s3://jsr-backups/daily/` after sourcing the file.

### 8.4 Schedule

Provisioning already enabled `jsr-backup.timer` (02:15 UTC every day, with catch-up after downtime through `Persistent=true`). Check the schedule with `systemctl list-timers jsr-backup.timer`. To alert on failures, watch `systemctl is-failed jsr-backup.service`.

If you prefer cron, disable the timer first so backups do not run twice:

```bash
# systemctl disable --now jsr-backup.timer
# cat > /etc/cron.d/jsr-backup <<'CRON'
15 2 * * * root set -a; . /etc/jsr/backup.env; set +a; /opt/jsr/infra/scripts/backup-r2.sh >> /var/log/jsr-backup.log 2>&1
CRON
```

Cron uses the host time zone, which is usually UTC on OCI platform images. Check with `timedatectl`. If you use cron, replace every `systemctl disable --now jsr-backup.timer` in section 9 with moving `/etc/cron.d/jsr-backup` aside.

**Recovery point objective:** up to 24 hours of writes, the time since the last nightly dump.

## 9. Restore procedure

`infra/scripts/restore-r2.sh <daily|weekly>/YYYY-MM-DD.dump.zst.age <new_db>` runs with `set -euo pipefail` and does the following:

1. downloads the archive and fully authenticates it with `age -d` and `zstd -d` before touching PostgreSQL;
2. runs `pg_restore --list` on the result;
3. creates `<new_db>` from `template0`. It refuses any existing name, including the live `jsr`;
4. restores with `--exit-on-error --single-transaction`;
5. runs `pg_amcheck --heapallindexed` and `ANALYZE`.

The script exits nonzero on the first failure. A failure in step 4 or 5 still leaves the newly created `<new_db>` behind. Nothing below renames a database unless the script succeeded, and a leftover target makes the next attempt fail at step 3 until you drop it.

The same scripts passed the T5.4 drill. All 5 tables (28 rows) matched by count and SHA-256 after a drop and restore. See [backup-restore-report.md](qa/backup-restore-report.md).

### 9.1 Monthly restore drill (non-destructive)

Run the drill on your workstation, so the age identity never touches the VM. It uses a separate Compose project with only PostgreSQL, so it cannot touch an existing `jsr` or `jsr-dev` stack or their volumes. Prerequisites: Docker Engine with Compose v2.24+, `age`, `zstd` and AWS CLI v2.

```bash
$ cd jsr-app                                                        # repository root
$ export COMPOSE_PROJECT_NAME=jsr-restore-drill                     # overrides "name: jsr" in every command below
$ export POSTGRES_PASSWORD=$(openssl rand -hex 16)
$ docker compose -f infra/docker-compose.yml up -d --wait postgres  # starts postgres only
$ export BACKUP_ENDPOINT=https://<ACCOUNT_ID>.r2.cloudflarestorage.com AWS_DEFAULT_REGION=auto
$ export AWS_ACCESS_KEY_ID=<jsr-backups-rw key> AWS_SECRET_ACCESS_KEY=<secret>
$ export AGE_IDENTITY_FILE=~/.jsr-secrets/jsr-backup.agekey
$ aws --endpoint-url "$BACKUP_ENDPOINT" s3 ls s3://jsr-backups/daily/    # pick the newest archive
$ infra/scripts/restore-r2.sh daily/2026-12-28.dump.zst.age jsr_drill
```

Leave `APP_ENV` unset. `restore-r2.sh` then uses the base Compose file only, and it inherits `COMPOSE_PROJECT_NAME`, so it restores into the drill container. Expect `Verified restore into jsr_drill`.

Clean up in the same shell, so the project name is still set. This removes only the `jsr-restore-drill` containers, network and volumes, which hold the restored production data:

```bash
$ docker compose -f infra/docker-compose.yml down -v
$ unset COMPOSE_PROJECT_NAME POSTGRES_PASSWORD AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AGE_IDENTITY_FILE
```

### 9.2 Parity check

This query is the one the T5.4 drill uses. Define it in a root shell on the VM and run it against the source and the restored database and `diff` the output. The two match exactly only when no writes happened in between, for example during a cutover with the app services stopped.

```bash
snapshot() {   # usage: snapshot <db>
  for t in users communities channels messages memberships; do
    docker compose -f /opt/jsr/infra/docker-compose.yml exec -T postgres psql -X -At -U jsr -d "$1" -c \
      "SELECT '$t', count(*), encode(sha256(convert_to(string_agg(row_data, E'\\n' ORDER BY row_data COLLATE \"C\"), 'UTF8')), 'hex')
       FROM (SELECT to_jsonb(t)::text AS row_data FROM $t t) rows"
  done
}
```

### 9.3 Production restore (data loss or corruption on the same host)

**Stop writers and backups.** Disable the timer so no backup of a broken or empty database overwrites a dated archive while you work:

```bash
# systemctl disable --now jsr-backup.timer
# jsr stop core-api gateway-ws media-worker notify-worker      # stop all writers; Postgres stays up
```

**Copy the age identity in temporarily**, from your workstation, into a root-only directory:

```bash
$ ssh opc@<PUBLIC_IP> "sudo install -d -m 0700 /root/jsr-restore && \
    sudo sh -c 'umask 077; cat > /root/jsr-restore/jsr-backup.agekey'" < ~/.jsr-secrets/jsr-backup.agekey
```

**Create the cutover script.** It stops at the first failed command or failed SQL statement. It restores into `jsr_restore`, prints what it restored, asks you to confirm, and only then swaps the database names in one transaction. If either rename fails, PostgreSQL rolls back both.

```bash
# cat > /root/jsr-restore/cutover.sh <<'SH'
set -euo pipefail
key=${1:?usage: cutover.sh daily/YYYY-MM-DD.dump.zst.age}
set -a; . /etc/jsr/backup.env; set +a
export AGE_IDENTITY_FILE=/root/jsr-restore/jsr-backup.agekey
sql() { docker compose -f /opt/jsr/infra/docker-compose.yml exec -T postgres psql -X -At -v ON_ERROR_STOP=1 -U jsr "$@"; }

/opt/jsr/infra/scripts/restore-r2.sh "$key" jsr_restore

version=$(sql -d jsr_restore -c "SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied")
(( version > 0 )) || { echo "jsr_restore has no applied migrations; not cutting over" >&2; exit 1; }
echo "jsr_restore: Goose version $version"
for t in users communities channels memberships messages; do
  count=$(sql -d jsr_restore -c "SELECT count(*) FROM $t")   # standalone, so set -e stops on a failed query
  printf '%-12s %s rows\n' "$t" "$count"
done
read -rp "Type CUTOVER to replace the live jsr database: " answer
[[ $answer == CUTOVER ]] || { echo "Aborted; jsr is unchanged" >&2; exit 1; }

sql -d postgres --single-transaction \
  -c "ALTER DATABASE jsr RENAME TO jsr_broken_$(date -u +%Y%m%d%H%M)" \
  -c "ALTER DATABASE jsr_restore RENAME TO jsr"
echo "Cutover complete"
SH
# chmod 0700 /root/jsr-restore/cutover.sh
```

**Run it** and check that it ends with `Cutover complete`:

```bash
# bash /root/jsr-restore/cutover.sh daily/2026-12-28.dump.zst.age
```

If it fails at any point, the live `jsr` database has not been renamed. Read the error, drop the partial target with `jsr exec -T postgres dropdb -U jsr --if-exists jsr_restore`, and run the script again, with an older archive if the archive itself is bad.

**Restart and verify.**

```bash
# jsr start core-api gateway-ws media-worker notify-worker
# jsr ps
```

Run the smoke tests from step 7. Clients reconnect and call `POST /v1/sync`. Messages written after the restored dump are gone from the server.

**Re-enable backups only after the application checks out.** The first run overwrites today's `daily/` archive with the restored data, and on Sundays (UTC) today's `weekly/` archive too. The script below copies each of those objects that exists to `hold/`, a prefix that `backup-r2.sh` never writes or prunes, and checks the copy's size. It enables the timer only when every object is either preserved or confirmed absent by an explicit 404 or `NoSuchKey`. Any other error, such as `AccessDenied`, a network failure or a failed copy, stops the script with the timer still disabled:

```bash
# cat > /root/jsr-restore/reenable-backups.sh <<'SH'
set -euo pipefail
set -a; . /etc/jsr/backup.env; set +a
export AWS_PAGER=""
r2() { aws --endpoint-url "$BACKUP_ENDPOINT" "$@"; }
size() { r2 s3api head-object --bucket jsr-backups --key "$1" --query ContentLength --output text; }

read -r day weekday < <(date -u '+%F %u')    # same UTC date and weekday as backup-r2.sh
keys=("daily/$day.dump.zst.age")
if [[ $weekday == 7 ]]; then keys+=("weekly/$day.dump.zst.age"); fi

for key in "${keys[@]}"; do
  if err=$(r2 s3api head-object --bucket jsr-backups --key "$key" 2>&1 >/dev/null); then
    r2 s3 cp "s3://jsr-backups/$key" "s3://jsr-backups/hold/$key" --only-show-errors
    src=$(size "$key")
    dst=$(size "hold/$key")
    [[ $dst == "$src" ]] || { echo "hold/$key is $dst bytes, $key is $src; timer stays disabled" >&2; exit 1; }
    echo "Preserved $key as hold/$key ($src bytes)"
  elif [[ $err == *"(404)"* || $err == *NoSuchKey* ]]; then
    echo "No $key in R2; nothing to preserve"
  else
    printf '%s\n' "$err" >&2
    echo "Could not confirm whether $key exists; timer stays disabled" >&2
    exit 1
  fi
done

systemctl enable --now jsr-backup.timer
systemctl start jsr-backup.service
journalctl -u jsr-backup.service -n 5 --no-pager
SH
# bash /root/jsr-restore/reenable-backups.sh
```

If it stops, fix the cause and run it again. Do not enable the timer by hand. The run also prunes `daily/` to the newest 7 archives, so copy any older archive you still need, such as the one you restored from, to `hold/` before running it. When it succeeds, remove the identity and scripts:

```bash
# shred -u /root/jsr-restore/jsr-backup.agekey /root/jsr-restore/cutover.sh /root/jsr-restore/reenable-backups.sh
# rmdir /root/jsr-restore
```

Drop `jsr_broken_*` once you no longer need it. Delete objects under `hold/` when you are done with them, because they count against R2 storage.

### 9.4 Full host loss

The new host starts with an empty database and the backup timer enabled. Keep the timer disabled until the restore succeeds, or the first 02:15 UTC run would replace that day's archive with a dump of the empty database.

1. Create a new A1 instance (step 2). Run step 3.2 with the same release tag.
2. Immediately disable backups, before `/etc/jsr/backup.env` exists:

   ```bash
   # systemctl disable --now jsr-backup.timer
   ```

3. Install `age` and AWS CLI with step 8.2. `restore-r2.sh` needs both, and provisioning does not install them.
4. Restore `infra/.env` and `/etc/jsr/backup.env` (both mode 0600) from your password manager, and recreate `/etc/jsr/compose.override.yml` and the `jsr` function (step 6).
5. Start only PostgreSQL. It creates an empty `jsr` database:

   ```bash
   # jsr up -d --wait postgres
   ```

6. Follow 9.3 from **Copy the age identity in** through **Run it**. The script renames the empty database to `jsr_broken_<timestamp>`, which you can drop after step 8.
7. Start the stack with `jsr up -d`. Update the `api` and `ws` A records if the public IP changed, then run the step 7 smoke tests.
8. Re-enable backups with `reenable-backups.sh` from the last blocks of 9.3, then remove the identity and scripts. Keep the timer disabled until that script succeeds.

R2 media needs no restore. It lives in Cloudflare and does not depend on the VM.

## 10. Upgrades and rollback

Publish the new tag first (3.1), then:

```bash
# systemctl start jsr-backup.service                    # fresh verified backup first
# cd /opt/jsr && git fetch --tags && git checkout <new-tag>
# sed -i 's/^IMAGE_TAG=.*/IMAGE_TAG=<new-tag>/' infra/.env
# jsr pull && jsr up -d && jsr ps
```

To roll back, set `IMAGE_TAG` back to the previous tag and run `jsr up -d`. Goose migrations are forward-only and run when `core-api` starts. If the new release added a migration that the old binary cannot handle, restore the pre-upgrade backup (9.3) instead of only switching images.

`gateway-ws` handles SIGTERM by sending `ForceResync(server_shutdown)` and closing with 1001, then it exits 0 (chaos drill 4). Clients reconnect and resync on their own.

## 11. Known gaps before go-live

These are open items found while writing this runbook. Each one needs its own task and PR.

| # | Gap | Effect | Workaround in this runbook |
|---|---|---|---|
| 1 | `release.yml` publishes `ghcr.io/jamshedpur-tech/jsr-<service>`, but `docker-compose.yml` expects `${IMAGE_PREFIX}/<service>` (default `ghcr.io/jamshedpur-tech/jsr-app/<service>`). | `IMAGE_PREFIX` alone cannot point at release images. | Explicit `image:` per service in the override (step 6). |
| 2 | `docker-compose.yml` does not pass `R2_PUBLIC_BASE_URL` to media-worker. | The `public_url` in presign responses points at the private S3 endpoint. | Set in the override (step 6). This does not fix peer delivery (gap 10). |
| 3 | `gateway-ws` `GOMEMLIMIT=320MiB` in Compose measured 280,920 kB RSS at 5,000 sockets, above the 250 MB gate. | RSS gate fails. | `GOMEMLIMIT: 195MiB` in the override, the value that passed. |
| 4 | The Caddyfile proxies every path on `ws.jamshedpur.tech`, including gateway `GET /metrics`. | Connection and subscription counters are public. | None. Block `/metrics` in Caddy in a follow-up. |
| 5 | `release.yml` has no step that supplies `google-services.json`. | CI-built AAB/APK ship with push disabled. | Build the Play release locally with the file in place (5.5). |
| 6 | The Android shell does not yet pass `onGoogleSignInRequested` to `JsrApp`. | Email OTP is the only working production login, so the Resend Free daily cap of 100 emails limits new sign-ins for everyone. The server side of Google sign-in is ready. | None. Wire Google sign-in before expecting more than about 100 OTP emails per day. |
| 7 | Load, chaos and backup runs used local x86-64 Docker stacks, and the security regression run used linux/amd64. The idle test held 5,000 sockets on **one** user identity (user 1). The latency test timed 63 receivers plus one untimed k6 observer. Cold start TTID was measured on Android 14 in Wave 6, but the scroll-jank device benchmark was never run, and no optimistic-send benchmark exists. | ARM64 capacity, distinct-user cost, many-reader latency, scroll jank and optimistic-send latency are unverified. | Rerun `tests/load` unchanged on the A1 before opening DNS. A distinct-user test needs driver changes first ([COST_AUDIT.md](COST_AUDIT.md#what-5000-concurrent-users-means-here)). Run `ChatScrollBenchmark` from `mobile/benchmark` on a device. |
| 8 | Security findings F3 (avatar key not tied to a verified object), F5 (access tokens survive family revocation for up to 15 minutes) and F6 (signature-only MIME check) are open. | Low or informational risk. | F6 is mitigated by the isolated `media.` origin and `nosniff` (4.3). |
| 9 | Nothing in production publishes `jsr.media.verify`. media-worker only consumes it. The T5.4 integration drill published verification jobs to JetStream itself. | Uploaded objects never become `verified`. The reaper deletes the row and the R2 object about one hour after the presign, so attachments in sent messages point at deleted objects. | None. **Go-live blocker for media.** Add a publisher, then pass the check in step 7.4. |
| 10 | The release app sets `MEDIA_BASE_URL` to `https://api.jamshedpur.tech` (`mobile/androidApp/build.gradle.kts`). `core-api` leaves `url` empty in outgoing attachments, so `UiMappers.kt` builds `https://api.jamshedpur.tech/<object_key>`. Caddy routes that path to `core-api`, which has no object route. | Peers cannot load images even when the object exists and is verified. | None in configuration. **Go-live blocker for media.** Needs a client or server change so peers read from `media.jamshedpur.tech`. |
