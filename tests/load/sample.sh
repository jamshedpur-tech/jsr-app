#!/usr/bin/env bash
set -euo pipefail
containers=(t51-{postgres,nats,valkey,core-api,gateway-ws,media-worker,notify-worker}-1)
limit=2500000000
if (( ${1:-0} == 0 || ${1:-0} == 5000 )); then limit=1200000000; fi
export LC_ALL=C
stats=$(docker stats --no-stream --format '{{.Name}} {{.MemUsage}}' "${containers[@]}")
echo "$stats"
sum=$(awk '
  BEGIN { scale["KiB"]=1024; scale["MiB"]=1048576; scale["GiB"]=1073741824 }
  { unit=$2; sub(/^[0-9.]+/, "", unit); if (!(unit in scale)) exit 1; sum+=$2*scale[unit] }
  END { if (NR!=7) exit 1; printf "%.0f",sum }
' <<<"$stats")
awk -v sum="$sum" 'BEGIN { printf "sum %.3f MiB\n", sum/1048576 }'
pid=$(docker inspect -f '{{.State.Pid}}' t51-gateway-ws-1)
rss=$(awk '/^VmRSS:/ {print $2}' "/proc/$pid/status")
echo "VmRSS: ${rss:?missing VmRSS} kB"
metrics=$(curl -fsS http://127.0.0.1:8081/metrics)
echo "$metrics"
if (( $# )); then
  grep -qx "gateway_active_connections $1" <<<"$metrics"
  grep -qx 'gateway_active_nats_subscriptions 2' <<<"$metrics"
  docker exec t51-nats-1 wget -qO- 'http://localhost:8222/connz?subs=1' |
    python3 -c '
import json, sys
subjects = [s for c in json.load(sys.stdin)["connections"] for s in c.get("subscriptions_list", [])]
n = subjects.count("jsr.chan.102.msg")
print("jsr.chan.102.msg subscriptions", n)
if n != 1: sys.exit(1)'
fi
if (( sum >= limit )); then echo "stack memory budget exceeded" >&2; exit 1; fi
if [[ ${CHECK_RSS:-} == idle ]] && (( rss*1024 >= 250000000 )); then
  echo "gateway RSS budget exceeded" >&2
  exit 1
fi
