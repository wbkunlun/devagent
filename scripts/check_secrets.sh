#!/bin/bash
# Secret / internal-endpoint red line (domains and IPs treated equally).
# docs/ is excluded by explicit decision: design docs cite internal-domain FORMS
# as rule text (e.g. spec section 7.8) and the as-built archive keeps evidence.
# Code / config / scripts / eval are fully scanned.
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SELF="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
PATTERNS='(weoa\.com|stgwebank|webank|wfaas\.weoa|code\.weoa|10\.[0-9]+\.[0-9]+\.[0-9]+|192\.168\.[0-9]+\.[0-9]+|172\.(1[6-9]|2[0-9]|3[01])\.[0-9]+\.[0-9]+|sk-[A-Za-z0-9]{16,}|AKIA[0-9A-Z]{16}|ghp_[A-Za-z0-9]{20,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)'
hits=$(find "${ROOT}" -type f \
  -not -path '*/.git/*' -not -path '*/.build/*' -not -path '*/docs/*' \
  -not -path "${SELF}" -not -name 'coverage.out' -print0 \
  | xargs -0 grep -nIE "${PATTERNS}" 2>/dev/null || true)
if [ -n "${hits}" ]; then
  echo "secrets check FAILED:"
  echo "${hits}"
  exit 1
fi
echo "secrets check OK"
