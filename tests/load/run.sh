#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../backend/services/gateway-ws"
ulimit -Sn 20000
export GOWORK=off
suite=../../../tests/load
case ${1:-all} in
  idle) CHECK_RSS=idle go run "$suite/loadgen.go" ;;
  fanout) go run "$suite/loadgen.go" -fanout -peers "${PEERS:-63}" ;;
  all)
    "$suite/sample.sh"
    "$suite/run.sh" idle
    # Wait for the final hijacked sockets to leave the hub.
    for _ in {1..30}; do
      if curl -fsS http://127.0.0.1:8081/metrics | grep -qx 'gateway_active_connections 0'; then
        exec "$suite/run.sh" fanout
      fi
      sleep 1
    done
    echo "gateway still has active sockets" >&2
    exit 1 ;;
  *) echo "usage: $0 [idle|fanout|all]" >&2; exit 2 ;;
esac
