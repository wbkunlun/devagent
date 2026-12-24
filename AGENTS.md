# AGENTS.md — devagent

Small, config-driven unattended development runtime (Go). Read this before changing code.

## Commands
- `make check` — full gate: fmt/vet/clock + tests + coverage(>=85%) + replay + secrets + agents-md + negative-tests
- `make replay` — synthetic end-to-end replay (two byte-identical runs)
- `make test` — unit tests
- `make lint-extra` — optional golangci-lint (`.golangci.yml`; skipped if not installed)
- `devagent run|triage|lint|retro|version` — the CLI (`make build` -> `.build/devagent`)
- Commits carry no external requirement-id prefix (this repo has no external tracker)

## Architecture (internal/)
- `ticket` — ticket contract + lint rules; `queue` — the ONLY ticket state transitions
- `gate` — Clock + Policy (FreePolicy default; WindowPolicy optional)
- `runner` — one round: lock -> policy -> load -> adapter -> gate -> report -> review -> archive
- `executor` — Adapter interface (ScriptAdapter default; CliAdapter: worktree + real agent CLI)
- `review` — independent reviewer (author != reviewer; verdict controls archive)
- `triage` — deterministic rules -> model stub -> escalate requires snooze
- `retro` — improvement ledger; 2nd recurrence -> gate candidate (write a checker)
- `state` — atomic JSON store (0600) + hash-chained audit JSONL
- `plugin` — feature gates, all OFF by default
- `eval/` — replay fixtures + TestReplay

## Non-negotiable rules (enforced-by)
- No direct time.Now/Since/Until under internal/ — inject a Clock. enforced-by: scripts/check_clock.sh
- Ticket state transitions only via internal/queue. enforced-by: scripts/negative_tests.sh
- Escalation without snoozeHours must not compile. enforced-by: scripts/negative_tests.sh
- Done=false => Diagnosis must be empty. enforced-by: internal/executor tests
- Verify budget exceeded => WARN audit event. enforced-by: internal/runner tests
- Audit chain tamper => Verify error. enforced-by: internal/state tests
- Review findings always recorded to the retro ledger. enforced-by: internal/runner tests
- Plugins stay off by default. enforced-by: internal/plugin tests
- Internal domains and IPs equally forbidden; docs/ excluded by decision (rule docs cite forms). enforced-by: scripts/check_secrets.sh
- AGENTS.md <= 40 lines. enforced-by: scripts/check_agents_md.sh
