#!/bin/bash
# AGENTS.md must stay <= 40 lines and carry enforced-by references.
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
F="${ROOT}/AGENTS.md"
if [ ! -f "${F}" ]; then
  echo "agents-md FAILED: AGENTS.md missing"
  exit 1
fi
lines=$(awk 'END{print NR}' "${F}")
if [ "${lines}" -gt 40 ]; then
  echo "agents-md FAILED: ${lines} lines > 40"
  exit 1
fi
if ! grep -q 'enforced-by' "${F}"; then
  echo "agents-md FAILED: no enforced-by references"
  exit 1
fi
echo "agents-md OK: ${lines} lines"
