#!/bin/bash
# internal/ must not call time.Now / time.Since / time.Until directly: every
# time dependency goes through an injected Clock (gate.Clock / func() time.Time).
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
hits=$(grep -rnE 'time\.(Now|Since|Until)\(' "${ROOT}/internal" --include='*.go' 2>/dev/null || true)
if [ -n "${hits}" ]; then
  echo "clock check FAILED: direct time calls under internal/:"
  echo "${hits}"
  exit 1
fi
echo "clock check OK: no direct time.Now/Since/Until under internal/"
