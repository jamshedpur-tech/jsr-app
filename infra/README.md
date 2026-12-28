# Single-node deployment

Run commands from the repository root with Docker Compose v2.24+.

## Local and CI

```bash
dev=(docker compose -f infra/docker-compose.yml -f infra/docker-compose.dev.yml)
"${dev[@]}" up -d --build postgres nats valkey minio-init
"${dev[@]}" logs minio-init
# Once the four service images are available
"${dev[@]}" up -d --build
```

The first build compiles MinIO and mc from pinned upstream Go revisions.
The initializer should exit with status 0. Dev uses separate volumes and
disables Caddy. Connect directly to 127.0.0.1 on 8080 (API), 8081 (WS),
8082 (media), 5432 (Postgres), 4222 (NATS), 6379 (Valkey), 9000 (S3)
and 9001 (console). MinIO uses localdev for both fields. Never deploy the
override or reuse its signing key.

## Production

Use a root-owned checkout at /opt/jsr. Run `sudo infra/scripts/oci-provision.sh`
on a fresh Oracle Linux 9.8 A1 host. Set FIREWALL_ZONE if the public NIC
uses a different zone. Audit existing rules and restrict public OCI ingress
to TCP 80/443 and UDP 443. Keep management access private. Point the API
and WS names at the host and allow ACME validation through Cloudflare.
Create jsr-media and jsr-backups with one-day incomplete multipart cleanup.
Configure upload CORS on jsr-media for trusted origins only.

Fill infra/.env from .env.example and run
`sudo docker compose -f infra/docker-compose.yml up -d`.
Images must support linux/arm64 in production and the local architecture
in dev. The proposed image contract uses /app healthcheck, PORT for HTTP,
and the environment in the Compose files. Caddy routes /v1/media/* to
media-worker. Confirm these conventions against the service builds before
rollout. Bound the combined connection pools below 100. Measure idle and
load RSS with docker stats on A1.

## Backup and recovery drill

Install age, zstd and AWS CLI v2 on the backup and recovery hosts. PostgreSQL
tools run in the Compose container. Generate an age identity offline and put
only the public recipient and scoped storage settings from .env.example in
/etc/jsr/backup.env. Run `sudo systemctl start jsr-backup.service` and check
`sudo journalctl -u jsr-backup.service`. The timer runs at 02:15 UTC and
also publishes a weekly copy on Sundays. Monitor total bucket usage.
Backups cover the jsr database, excluding cluster roles and media objects.

For a local drill, use the running dev stack and a disposable age identity.

```bash
export APP_ENV=dev BACKUP_ENDPOINT=http://127.0.0.1:9000
export AWS_ACCESS_KEY_ID=localdev AWS_SECRET_ACCESS_KEY=localdev AWS_DEFAULT_REGION=us-east-1
export AGE_IDENTITY_FILE="$(mktemp -d)/identity"
age-keygen -o "$AGE_IDENTITY_FILE"
export AGE_PUBLIC_KEY="$(age-keygen -y "$AGE_IDENTITY_FILE")"
infra/scripts/backup-r2.sh
infra/scripts/restore-r2.sh "daily/$(date -u +%F).dump.zst.age" jsr_drill
```

For R2 recovery, export the backup settings and AGE_IDENTITY_FILE on an
isolated recovery host with a clean production PostgreSQL service. Omit
APP_ENV=dev. Supply a daily or weekly key and a fresh database name as
above. Allow temporary space for the decrypted dump. Restore authenticates
the archive, imports in one transaction and runs pg_amcheck and ANALYZE.
If a check fails, inspect the target and retry with a fresh name. Compare
application records and migration versions before any manual cutover.
