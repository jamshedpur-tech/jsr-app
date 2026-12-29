#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
export IMAGE_PREFIX=t51 IMAGE_TAG=local
compose=(docker compose -p t51 -f infra/docker-compose.yml -f infra/docker-compose.dev.yml -f tests/load/compose.yml)
services=(core-api gateway-ws notify-worker media-worker)
if [[ ${1:-} == down ]]; then
  "${compose[@]}" down
  exit
fi
for service in "${services[@]}"; do
  (cd backend/services/"$service"
   CGO_ENABLED=0 GOWORK=off go build -trimpath -ldflags="-s -w" -o ../../../tests/load/."$service" ./cmd/"$service")
  tar -C tests/load --transform="s/^\.$service$/app/" -cf - ".$service" |
    docker import -c 'USER 65532' -c 'ENTRYPOINT ["/app"]' - "t51/$service:local"
  rm "tests/load/.$service"
done
"${compose[@]}" up -d --wait postgres nats valkey
# Skip the unused dev MinIO build and initializer.
"${compose[@]}" up -d --no-deps --wait --wait-timeout 60 "${services[@]}"
