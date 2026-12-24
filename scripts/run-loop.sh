#!/bin/bash
# Foreground trigger loop: run one devagent round every INTERVAL seconds.
# Usage: scripts/run-loop.sh [interval-seconds]
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN="${DEVAGENT_BIN:-${ROOT}/.build/devagent}"
CFG="${DEVAGENT_CONFIG:-${ROOT}/devagent.yaml}"
INTERVAL="${1:-300}"

# Pre-flight: fail fast instead of spinning a broken loop unattended.
[ -x "${BIN}" ] || { echo "devagent binary not found: ${BIN} (run: make build)" >&2; exit 1; }
case "${INTERVAL}" in
  (*[!0-9]*|'') echo "interval must be a positive integer: ${INTERVAL}" >&2; exit 1 ;;
esac

while true; do
  "${BIN}" run --config "${CFG}" || echo "devagent run failed (rc=$?)"
  sleep "${INTERVAL}"
done
