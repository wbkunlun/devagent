#!/bin/bash
# Foreground trigger loop: run one devagent round every INTERVAL seconds.
# Usage: scripts/run-loop.sh [interval-seconds]
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN="${DEVAGENT_BIN:-${ROOT}/.build/devagent}"
CFG="${DEVAGENT_CONFIG:-${ROOT}/devagent.yaml}"
INTERVAL="${1:-300}"

while true; do
  "${BIN}" run --config "${CFG}" || echo "devagent run failed (rc=$?)"
  sleep "${INTERVAL}"
done
