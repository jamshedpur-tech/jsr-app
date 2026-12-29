#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
source ./stack.sh
start_stack core-api gateway-ws media-worker notify-worker
NOTIFY_CONTAINER=$(compose ps -q notify-worker)
export NOTIFY_CONTAINER
export GOWORK=off
go vet -tags integration ./...
go test -race -count=1 -tags integration -v ./...
