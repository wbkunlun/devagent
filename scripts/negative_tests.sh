#!/bin/bash
# Negative proofs: the guardrails must fail closed.
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "${ROOT}" || exit 1
fail=0

# 1) Escalator without snoozeHours must NOT compile (type-level anti-spam).
NEG="${ROOT}/.build/negative"
mkdir -p "${NEG}"
cat > "${NEG}/escalate_no_snooze.go" <<'GO'
package main

import "github.com/wbkunlun/devagent/internal/triage"

func main() {
	var e triage.Escalator
	f := triage.Finding{Kind: "overload", ID: "x"}
	d := triage.Decision{Op: "escalate"}
	_ = e.Escalate(f, d) // missing snoozeHours: must fail to compile
}
GO
if go build -o /dev/null "./.build/negative/escalate_no_snooze.go" >/dev/null 2>&1; then
  echo "negative FAILED: Escalate without snoozeHours compiled"
  fail=1
else
  echo "negative OK: Escalate without snoozeHours does not compile"
fi

# 2) Ticket state transitions live only in queue (atomic writes stay in
#    state/retro storage): no os.Rename elsewhere under internal/.
renames=$(grep -rn 'os\.Rename(' "${ROOT}/internal" --include='*.go' \
  | grep -v 'internal/queue/' | grep -v 'internal/state/' | grep -v 'internal/retro/' || true)
if [ -n "${renames}" ]; then
  echo "negative FAILED: os.Rename outside queue/state/retro:"
  echo "${renames}"
  fail=1
else
  echo "negative OK: no os.Rename outside internal/queue, internal/state, internal/retro"
fi

# 3) Illegal transitions are rejected at runtime.
if go test ./internal/queue -run TestTransitions -count=1 >/dev/null 2>&1; then
  echo "negative OK: queue transition test"
else
  echo "negative FAILED: queue transition test"
  fail=1
fi

# 4) Runtime escalate-without-snooze guard.
if go test ./internal/triage -run TestEscalateRequiresSnooze -count=1 >/dev/null 2>&1; then
  echo "negative OK: escalate snooze runtime guard"
else
  echo "negative FAILED: escalate snooze runtime guard"
  fail=1
fi

# 5) The shipped binary must not link any plugin implementation (all gates off).
deps=$(go list -deps ./cmd/devagent 2>/dev/null | grep 'internal/plugin' || true)
if [ -n "${deps}" ]; then
  echo "negative FAILED: binary links internal/plugin:"
  echo "${deps}"
  fail=1
else
  echo "negative OK: binary import graph contains no internal/plugin"
fi

# 6) ExecResult honest-boundary invariant.
if go test ./internal/executor -run TestValidateResultInvariant -count=1 >/dev/null 2>&1; then
  echo "negative OK: ExecResult invariant"
else
  echo "negative FAILED: ExecResult invariant"
  fail=1
fi

exit ${fail}
