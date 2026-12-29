#!/usr/bin/env bash
# Sourced by both T5.4 runners. Never reuse the developer's Compose project.
set -euo pipefail
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
export COMPOSE_PROJECT_NAME="jsr-test-$(basename "$scratch" | tr '[:upper:]' '[:lower:]' | tr -d .)"
export APP_ENV=dev IMAGE_PREFIX="$COMPOSE_PROJECT_NAME" IMAGE_TAG=local
export MINIO_PUBLIC_ENDPOINT=http://127.0.0.1:9000
export COMPOSE_DISABLE_ENV_FILE=1
compose() {
    docker compose -f "$root/infra/docker-compose.yml" -f "$root/infra/docker-compose.dev.yml" -f "$root/backend/tests/integration/compose.test.yml" "$@"
}
cleanup() {
    rm -rf -- "$scratch"
    compose down -v --remove-orphans >&2 || true
    for service in "$@"; do
        docker image rm "$IMAGE_PREFIX/$service:$IMAGE_TAG" >/dev/null 2>&1 || true
    done
}
start_stack() {
    local service
    services=("$@")
    trap 'cleanup "${services[@]}"' EXIT
    for service in "$@"; do
        mkdir "$scratch/$service"
        (cd "$root/backend/services/$service" && GOWORK=off CGO_ENABLED=0 go build -mod=readonly -o "$scratch/$service/app" "./cmd/$service")
        docker build -q -t "$IMAGE_PREFIX/$service:$IMAGE_TAG" -f - "$scratch/$service" <<'DOCKER'
FROM scratch
COPY app /app
ENTRYPOINT ["/app"]
DOCKER
    done
    docker build -q -t minio/minio:jsr-dev "$root/infra/minio"
    compose up --no-build --wait --wait-timeout 90 postgres nats valkey minio
    compose run --no-deps --rm minio-init
    compose up --no-build --no-deps --wait --wait-timeout 90 "$@"
}
