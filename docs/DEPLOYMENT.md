# Production deployment runbook

This runbook takes jamshedpur.tech from an empty Oracle Cloud tenancy to a running production stack with nightly encrypted backups and a tested restore. Everything here stays inside free tiers. [COST_AUDIT.md](COST_AUDIT.md) has the line-by-line audit.

| Target | Value |
|---|---|
| Host | OCI Always Free `VM.Standard.A1.Flex`, 2 OCPU / 12 GB RAM, Oracle Linux 9.8 `aarch64` |
| Edge | Caddy 2 on TCP 80/443 and UDP 443 (HTTP/3), automatic ACME certificates |
| Public names | `api.jamshedpur.tech` (core-api, plus media-worker under `/v1/media/*`), `ws.jamshedpur.tech` (gateway-ws), `media.jamshedpur.tech` (R2 public delivery) |
| Object storage | Cloudflare R2: `jsr-media` (uploads) and `jsr-backups` (encrypted dumps) |
| Providers | Google OAuth (ID token verification), Resend (Email OTP), Firebase Cloud Messaging HTTP v1 |
| Images | `linux/arm64` images on GHCR, built by `.github/workflows/release.yml` |

Commands prefixed with `#` run as root on the VM, which you can get with `sudo -i`. Commands prefixed with `$` run on your workstation. Never commit anything produced in this runbook. `.env`, keys, `*.age` identities and Firebase files are gitignored and blocked by the `security` workflow.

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

Create these accounts. All of them have a free tier that covers the MVP.

- Oracle Cloud (Always Free tenancy). Note your **home region**, because Always Free compute must be created there.
- Cloudflare (Free plan) with the `jamshedpur.tech` zone active, and R2 enabled on the account.
- Resend (Free plan).
- Google Cloud project for the OAuth client, and a Firebase project on the Spark plan. These can be the same project.
- GitHub access to `jamshedpur-tech/jsr-app` for release tags.

Workstation tools: `ssh`, `openssl`, `age` 1.2+, `jq`, and AWS CLI v2.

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

Finally, go to **Billing → Budgets** and create a budget with an alert at the smallest amount, for example USD 1. Any charge then pages you. See [COST_AUDIT.md](COST_AUDIT.md#oci-idle-reclamation-risk) for the idle-reclamation policy.

## 3. Provision the host

```bash
$ ssh opc@<PUBLIC_IP>
# dnf install -y git
# git clone https://github.com/jamshedpur-tech/jsr-app.git /opt/jsr
# cd /opt/jsr && git checkout <release-tag>     # for example v1.0.0
# infra/scripts/oci-provision.sh
```

`infra/scripts/oci-provision.sh` is idempotent. It:

- checks that it is running as root on Oracle Linux 9 `aarch64`;
- installs `firewalld`, `dnf-plugins-core` and `zstd`, then opens 80/tcp, 443/tcp and 443/udp in the default zone (override with `FIREWALL_ZONE=<zone>`) and leaves your SSH rules alone;
- installs `infra/sysctl/99-jsr-ws.conf` for WebSocket scale (`fs.file-max = 2097152`, `somaxconn = 65535`, wider ephemeral port range, 16 MiB socket buffers);
- installs Docker CE, Buildx and the Compose plugin from the Docker RHEL repository, then prints `docker compose version`;
- creates `/etc/jsr` (mode 0700) and installs `jsr-backup.service` plus `jsr-backup.timer` (02:15 UTC daily, `Persistent=true`). The service is skipped until `/etc/jsr/backup.env` exists.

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
| `jsr-backups-rw` | `jsr-backups` | backup timer and restore | `/etc/jsr/backup.env` and your offline restore kit |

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
```

The presigned PUT signs `Content-Type`, `Content-Length` and `If-None-Match: *`. That is why `If-None-Match` must be an allowed header. Do **not** add an expiry rule to `jsr-backups`. `backup-r2.sh` prunes its own objects (7 daily, 4 weekly), and only after a verified upload.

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

Set `IMAGE_TAG` to the release tag you are deploying, for example `v1.0.0`. Never use `latest` in production. Leave `IMAGE_PREFIX` as is, because the override file in step 6 sets the exact image names.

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

### 5.5 Firebase Cloud Messaging

**Server (`notify-worker`):**

1. In **Firebase console → Project settings → Cloud Messaging**, confirm that *Firebase Cloud Messaging API (V1)* is enabled.
2. In **Project settings → Service accounts → Generate new private key**, download the JSON to your workstation.
3. Convert the file to one line and paste it single-quoted into `.env`, then delete the download:

   ```bash
   $ printf "FCM_CREDENTIALS_JSON='%s'\n" "$(jq -c . service-account.json)"
   $ shred -u service-account.json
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
      # Public delivery URL for uploaded objects (R2 custom domain from step 4.3).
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

1. **Publish images.** Push a release tag, for example `git tag v1.0.0 && git push origin v1.0.0`. `release.yml` then builds `linux/arm64` images for the four services and pushes `:<tag>` and `:latest`. In **GitHub → Packages**, set each `jsr-*` container package to **Public** so the VM can pull it anonymously without a stored token.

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

   Then sign in on a release build with Email OTP. Confirm that the code arrives by email and that the response carries no `dev_otp_hint`. Send a message between two devices and attach an image. The image should load from `https://media.jamshedpur.tech/...`.

4. **Record a baseline.** Run `docker stats --no-stream` and keep the output. The load report measured 349.562 MiB for the seven non-Caddy containers at 5,000 idle sockets, on x86-64. This is the first ARM64 measurement, so note it in `docs/qa/` in a follow-up PR.

## 8. Nightly encrypted backups

`infra/scripts/backup-r2.sh` streams `pg_dump -Fc` from the Postgres container through `zstd -T0 -9` and `age -r <recipient>`. It uploads the archive to `s3://jsr-backups/daily/YYYY-MM-DD.dump.zst.age`, downloads it again and compares SHA-256, and only then prunes to the newest 7 daily archives. On Sundays it also publishes `weekly/`, keeping 4. Backups cover the `jsr` database. They exclude cluster roles and R2 media objects.

### 8.1 Create the age identity offline

Run this on your workstation, never on the VM:

```bash
$ age-keygen -o jsr-backup.agekey      # prints "Public key: age1..."
```

Store `jsr-backup.agekey` in your password manager or on offline media. Without it, no backup can be decrypted. Only the `age1...` recipient goes to the VM.

### 8.2 Install the backup tools on the VM

```bash
# dnf install -y oracle-epel-release-el9 && dnf install -y age unzip
# curl -fsSLo /tmp/awscliv2.zip https://awscli.amazonaws.com/awscli-exe-linux-aarch64.zip
# unzip -q /tmp/awscliv2.zip -d /tmp && /tmp/aws/install && rm -rf /tmp/aws /tmp/awscliv2.zip
# age --version && aws --version
```

If `age` is not available from EPEL, install the `linux-arm64` release binary from <https://github.com/FiloSottile/age/releases> into `/usr/local/bin`.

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

A successful run logs `Verified s3://jsr-backups/daily/<date>.dump.zst.age (<sha256>  -)`. A digest mismatch exits nonzero, and the script deletes nothing.

### 8.4 Schedule

Provisioning already enabled `jsr-backup.timer` (02:15 UTC every day, with catch-up after downtime through `Persistent=true`). Check the schedule with `systemctl list-timers jsr-backup.timer`. To alert on failures, watch `systemctl is-failed jsr-backup.service`.

If you prefer cron, disable the timer first so backups do not run twice:

```bash
# systemctl disable --now jsr-backup.timer
# cat > /etc/cron.d/jsr-backup <<'CRON'
15 2 * * * root set -a; . /etc/jsr/backup.env; set +a; /opt/jsr/infra/scripts/backup-r2.sh >> /var/log/jsr-backup.log 2>&1
CRON
```

Cron uses the host time zone, which is usually UTC on OCI platform images. Check with `timedatectl`.

**Recovery point objective:** up to 24 hours of writes, the time since the last nightly dump.

## 9. Restore procedure

`infra/scripts/restore-r2.sh <daily|weekly>/YYYY-MM-DD.dump.zst.age <new_db>` does the following:

1. downloads the archive and fully authenticates it with `age -d` and `zstd -d` before touching PostgreSQL;
2. runs `pg_restore --list` on the result;
3. creates `<new_db>` from `template0`. It refuses any existing name, including the live `jsr`;
4. restores with `--exit-on-error --single-transaction`;
5. runs `pg_amcheck --heapallindexed` and `ANALYZE`.

The same scripts passed the T5.4 drill. All 5 tables (28 rows) matched by count and SHA-256 after a drop and restore. See [backup-restore-report.md](qa/backup-restore-report.md).

### 9.1 Monthly restore drill (non-destructive)

Run the drill on your workstation against the local dev stack, so the age identity never touches the VM:

```bash
$ IMAGE_PREFIX=jsr-local IMAGE_TAG=dev make compose-dev-up     # see README quick start
$ export APP_ENV=dev BACKUP_ENDPOINT=https://<ACCOUNT_ID>.r2.cloudflarestorage.com
$ export AWS_DEFAULT_REGION=auto AWS_ACCESS_KEY_ID=<jsr-backups-rw key> AWS_SECRET_ACCESS_KEY=<secret>
$ export AGE_IDENTITY_FILE=/path/to/jsr-backup.agekey
$ infra/scripts/restore-r2.sh "daily/$(date -u +%F).dump.zst.age" jsr_drill
```

Expect `Verified restore into jsr_drill`. Afterwards run `make compose-dev-down` to delete the dev volumes, which include the restored production data.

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

```bash
# systemctl stop jsr-backup.timer
# jsr stop core-api gateway-ws media-worker notify-worker      # stop all writers; Postgres stays up
# set -a; . /etc/jsr/backup.env; set +a
# export AGE_IDENTITY_FILE=/root/jsr-backup.agekey              # copy in temporarily (scp, mode 0600)
# day=2026-12-28                                                 # pick the archive to restore
# /opt/jsr/infra/scripts/restore-r2.sh "daily/$day.dump.zst.age" jsr_restore
# docker compose -f /opt/jsr/infra/docker-compose.yml exec -T postgres psql -X -U jsr -d postgres \
    -c "ALTER DATABASE jsr RENAME TO jsr_broken_$(date -u +%Y%m%d)" \
    -c "ALTER DATABASE jsr_restore RENAME TO jsr"
# jsr start core-api gateway-ws media-worker notify-worker
# shred -u "$AGE_IDENTITY_FILE"; systemctl start jsr-backup.timer
```

Run the smoke tests from step 7. Once the application checks out, drop `jsr_broken_*`. Clients reconnect and call `POST /v1/sync`. Messages written after the restored dump are gone from the server.

### 9.4 Full host loss

1. Create a new A1 instance and repeat steps 2–3.
2. Restore `infra/.env` and `/etc/jsr/backup.env` from your password manager, and recreate `/etc/jsr/compose.override.yml` (step 6).
3. Start only Postgres with `jsr up -d postgres`. It creates an empty `jsr` database.
4. Restore into `jsr_restore` as in 9.3. Then drop the empty database with `docker compose -f /opt/jsr/infra/docker-compose.yml exec -T postgres dropdb -U jsr jsr` and rename `jsr_restore` to `jsr` with `ALTER DATABASE jsr_restore RENAME TO jsr`.
5. `jsr up -d`. Update the `api` and `ws` A records if the public IP changed, then run the step 7 smoke tests.

R2 media needs no restore. It lives in Cloudflare and does not depend on the VM.

## 10. Upgrades and rollback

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
| 2 | `docker-compose.yml` does not pass `R2_PUBLIC_BASE_URL` to media-worker. | Media URLs fall back to the private S3 endpoint and anonymous reads fail. | Set in the override (step 6). |
| 3 | `gateway-ws` `GOMEMLIMIT=320MiB` in Compose measured 280,920 kB RSS at 5,000 sockets, above the 250 MB gate. | RSS gate fails. | `GOMEMLIMIT: 195MiB` in the override, the value that passed. |
| 4 | The Caddyfile proxies every path on `ws.jamshedpur.tech`, including gateway `GET /metrics`. | Connection and subscription counters are public. | None. Block `/metrics` in Caddy in a follow-up. |
| 5 | `release.yml` has no step that supplies `google-services.json`. | CI-built AAB/APK ship with push disabled. | Build the Play release locally with the file in place (5.5). |
| 6 | The Android shell does not yet pass `onGoogleSignInRequested` to `JsrApp`. | Email OTP is the only working production login. The server side of Google sign-in is ready. | None needed for launch. |
| 7 | Load, chaos, security and backup runs were on x86-64 loopback. Device benchmarks (TTID, jank, optimistic send) were never run. | ARM64 capacity and client SLOs are unverified. | Repeat `tests/load` on the A1 before opening DNS. Run `mobile/benchmark` on a device. |
| 8 | Security findings F3 (avatar key not tied to a verified object), F5 (access tokens survive family revocation for up to 15 minutes) and F6 (signature-only MIME check) are open. | Low or informational risk. | F6 is mitigated by the isolated `media.` origin and `nosniff` (4.3). |
