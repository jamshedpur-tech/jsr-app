#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
export CHAOS_DIR
CHAOS_DIR=$(mktemp -d "$PWD/tests/chaos/run.XXXXXXXX")
project="jsr-chaos-${CHAOS_DIR##*.}"
compose=(docker compose -p "${project,,}" -f infra/docker-compose.yml
         -f infra/docker-compose.dev.yml -f tests/chaos/compose.yml)
cleanup() {
    if [[ -n ${NATS_ID:-} ]]; then
        docker unpause "$NATS_ID" >/dev/null 2>&1 || true
    fi
    "${compose[@]}" down -v --timeout 6
    rm -rf "$CHAOS_DIR"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# Keep Go's workspace checksums local to this run.
export GOWORK="$CHAOS_DIR/go.work"
sed "s|\./|$PWD/backend/|g" backend/go.work > "$GOWORK"
sed 's/max_file_store: 1GB/max_file_store: 2GB/' infra/nats.conf > "$CHAOS_DIR/nats.conf"
(
    cd backend
    CGO_ENABLED=0 go build -o "$CHAOS_DIR/" ./services/{core-api,gateway-ws}/cmd/...
    go vet ../tests/chaos/drills_test.go
    go test -c -o "$CHAOS_DIR/drills" ../tests/chaos/drills_test.go
)
"${compose[@]}" up -d --wait --wait-timeout 60 core-api gateway-ws
export NATS_ID VALKEY_ID POSTGRES_ID GATEWAY_ID
NATS_ID=$("${compose[@]}" ps -q nats)
VALKEY_ID=$("${compose[@]}" ps -q valkey)
POSTGRES_ID=$("${compose[@]}" ps -q postgres)
GATEWAY_ID=$("${compose[@]}" ps -q gateway-ws)
"$CHAOS_DIR/drills" -test.v -test.timeout=90s
