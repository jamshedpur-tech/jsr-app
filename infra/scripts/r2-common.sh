#!/usr/bin/env bash
# Shared by the two entry points. Keep backup credentials out of Go containers.
set -euo pipefail
umask 077
: "${BACKUP_ENDPOINT:?Set the R2 or MinIO S3 endpoint}"
: "${AWS_ACCESS_KEY_ID:?Missing backup access key}"
: "${AWS_SECRET_ACCESS_KEY:?Missing backup secret}"
export AWS_DEFAULT_REGION="${AWS_DEFAULT_REGION:-auto}" AWS_PAGER=""
export AWS_REQUEST_CHECKSUM_CALCULATION=when_required
# Used by both entry points.
# shellcheck disable=SC2034
readonly bucket=jsr-backups
infra=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
compose=(docker compose -f "$infra/docker-compose.yml")
if [[ ${APP_ENV:-production} == dev ]]; then
    compose+=(-f "$infra/docker-compose.dev.yml")
fi
postgres() {
    "${compose[@]}" exec -T postgres "$@"
}
storage() {
    aws --endpoint-url "$BACKUP_ENDPOINT" "$@"
}
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
