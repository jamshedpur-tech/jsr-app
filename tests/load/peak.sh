#!/usr/bin/env bash
# Run alongside run.sh. Keep the largest simultaneous seven-container sum.
set -euo pipefail
cd "$(dirname "$0")"
peak=0
for ((i=1; i<=${1:-160}; i++)); do
  sample=$(./sample.sh)
  total=$(awk '/^sum / {print $2}' <<<"$sample")
  if awk -v n="$total" -v p="$peak" 'BEGIN {exit !(n>p)}'; then
    peak=$total
    largest=$sample
  fi
done
printf 'Highest of %d snapshots\n%s\n' "$((i-1))" "$largest"
