# eval — synthetic end-to-end replay

`TestReplay` (in `replay_test.go`) is the walking skeleton:

1. `devagent lint` — good ticket: 0 errors; bad ticket: exactly 1 error, non-zero exit
2. `devagent run` — synthetic repo + script adapter: simple-fix → `done/`,
   scope-violation → `changed/` (independent review blocks it), bad ticket auto-parked
   into `paused/` by `queue.Load`
3. run #2 — the same finding class recurs → `retro` ledger emits a `gate-candidate`
   item ("错两次写成检查器")
4. `devagent triage` — deterministic rules + stub judge + escalate requires snooze;
   second round skips snoozed items
5. audit hash chain verifies after every round
6. the whole scenario runs twice in the same scratch directory; all outputs must
   be byte-identical (deterministic clock + fixed git dates)

Run: `make replay` (or `go test ./eval -run TestReplay -count=1 -v`).

Fixtures: `fixtures/simple-fix/` (repo + good/bad tickets), `fixtures/scope-violation/`,
`fixtures/adapter.sh` (slug-dispatched script adapter), `fixtures/triage-findings.json`.
