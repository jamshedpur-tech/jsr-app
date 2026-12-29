#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../backend/services/gateway-ws"
# Stock fuzzingclient expects echo. Use authenticated raw frames against dev.
GOWORK=off go test -count=1 -timeout=60s -v ../../../tests/autobahn/wire_test.go
