#!/usr/bin/env bash
# Usage:
#   measure-resources.sh start
#   measure-resources.sh report <title>
set -euo pipefail

samples="${RUNNER_TEMP:?RUNNER_TEMP is not set}/resources.csv"

sample() {
  local disk mem
  disk="$(df --output=used,avail -B1M / | awk 'NR==2 {print $1 "," $2}')"
  mem="$(awk '/^MemTotal/ {t=$2} /^MemAvailable/ {a=$2} END {printf "%d,%d", (t-a)/1024, a/1024}' /proc/meminfo)"
  echo "$disk,$mem"
}

case "${1:-}" in
  start)
    sample > "$samples"
    nohup "$0" loop > /dev/null 2>&1 &
    ;;
  loop)
    while true; do
      sample >> "$samples"
      sleep 2
    done
    ;;
  report)
    echo "### Resources: ${2:?title is required}"
    echo
    echo "| Disk added at peak | Lowest disk free | Peak memory used | Lowest memory available |"
    echo "|---|---|---|---|"
    awk -F, '
      NR==1 {start=$1; disk=$2; mem=$4}
      {if ($1>used) used=$1; if ($2<disk) disk=$2; if ($3>peak) peak=$3; if ($4<mem) mem=$4}
      END {printf "| %d MiB | %d MiB | %d MiB | %d MiB |\n", used-start, disk, peak, mem}' "$samples"
    ;;
  *)
    sed -n '2,4p' "$0" >&2
    exit 1
    ;;
esac
