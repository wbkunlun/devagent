// Package eval_test contains the synthetic end-to-end replay ("walking
// skeleton"). It builds the real CLI binary and drives the full chain twice in
// the same scratch directory, asserting the two runs are byte-identical.
package eval_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/wbkunlun/devagent/internal/state"
)

const fixedNow = "2026-12-24T12:00:00+08:00"

type replayEnv struct {
	t    *testing.T
	root string
	bin  string
	work string
}

func newReplayEnv(t *testing.T) *replayEnv {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(wd) // eval/ -> repo root
	base := t.TempDir()
	bin := filepath.Join(base, "bin", "devagent")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", bin, "./cmd/devagent")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return &replayEnv{t: t, root: root, bin: bin, work: filepath.Join(base, "work")}
}

func (e *replayEnv) run(args ...string) (string, int) {
	e.t.Helper()
	cmd := exec.Command(e.bin, args...)
	cmd.Dir = e.work
	cmd.Env = append(os.Environ(), "DEVAGENT_CALLER=replay")
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			e.t.Fatalf("run %v: %v", args, err)
		}
		code = ee.ExitCode()
	}
	return string(out), code
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=tester", "GIT_AUTHOR_EMAIL=tester@example.invalid",
		"GIT_COMMITTER_NAME=tester", "GIT_COMMITTER_EMAIL=tester@example.invalid",
		"GIT_AUTHOR_DATE=2026-12-24T12:00:00+08:00", "GIT_COMMITTER_DATE=2026-12-24T12:00:00+08:00",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustWrite(t *testing.T, p, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func (e *replayEnv) writeOut(name, content string) {
	e.t.Helper()
	mustWrite(e.t, filepath.Join(e.work, "eval-out", name), content, 0o644)
}

// setup (re)creates the scratch directory from fixtures. Same path every run.
func (e *replayEnv) setup() {
	e.t.Helper()
	if err := os.RemoveAll(e.work); err != nil {
		e.t.Fatal(err)
	}
	for _, d := range []string{"queue", "state", "audit", "repo", "eval-out"} {
		if err := os.MkdirAll(filepath.Join(e.work, d), 0o755); err != nil {
			e.t.Fatal(err)
		}
	}
	seed := filepath.Join(e.root, "eval/fixtures/simple-fix/repo")
	entries, err := os.ReadDir(seed)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, ent := range entries {
		b, err := os.ReadFile(filepath.Join(seed, ent.Name()))
		if err != nil {
			e.t.Fatal(err)
		}
		mustWrite(e.t, filepath.Join(e.work, "repo", ent.Name()), string(b), 0o644)
	}
	// Adapter script.
	adapterSrc, err := os.ReadFile(filepath.Join(e.root, "eval/fixtures/adapter.sh"))
	if err != nil {
		e.t.Fatal(err)
	}
	mustWrite(e.t, filepath.Join(e.work, "adapter.sh"), string(adapterSrc), 0o755)

	repo := filepath.Join(e.work, "repo")
	git(e.t, repo, "init", "-q", "-b", "main")
	git(e.t, repo, "add", ".")
	git(e.t, repo, "commit", "-q", "-m", "init")

	cfg := fmt.Sprintf(`queue_root: %s
state_dir: %s
audit_dir: %s
schedule:
  mode: free
adapter:
  kind: script
  script: %s
freshness_seconds: 0
verify_budget: 1
no_proxy: localhost
`, filepath.Join(e.work, "queue"), filepath.Join(e.work, "state"), filepath.Join(e.work, "audit"), filepath.Join(e.work, "adapter.sh"))
	mustWrite(e.t, filepath.Join(e.work, "devagent.yaml"), cfg, 0o644)

	e.writeTicket("simple-fix", "eval/fixtures/simple-fix/ticket.md.tmpl", "2026-12-24-simple-fix.md")
	e.writeTicket("bad-ticket", "eval/fixtures/simple-fix/bad-ticket.md.tmpl", "2026-12-24-bad-ticket.md")
	e.writeTicket("scope-violation", "eval/fixtures/scope-violation/ticket.md.tmpl", "2026-12-24-scope-violation.md")
}

func (e *replayEnv) writeTicket(name, tmplRel, fileName string) {
	e.t.Helper()
	tmpl := mustRead(e.t, filepath.Join(e.root, tmplRel))
	content := strings.ReplaceAll(tmpl, "@REPO@", filepath.Join(e.work, "repo"))
	p := filepath.Join(e.work, "queue", "pending", fileName)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	mustWrite(e.t, p, content, 0o644)
}

func (e *replayEnv) mustNotExist(rel string) {
	e.t.Helper()
	if _, err := os.Stat(filepath.Join(e.work, rel)); err == nil {
		e.t.Errorf("%s should not exist", rel)
	}
}

func (e *replayEnv) mustExist(rel string) {
	e.t.Helper()
	if _, err := os.Stat(filepath.Join(e.work, rel)); err != nil {
		e.t.Errorf("%s should exist: %v", rel, err)
	}
}

type runSummary struct {
	Processed int    `json:"processed"`
	Done      int    `json:"done"`
	Changed   int    `json:"changed"`
	Failed    int    `json:"failed"`
	Skipped   int    `json:"skipped"`
	Note      string `json:"note"`
}

type triageDecision struct {
	Op        string `json:"op"`
	Reason    string `json:"reason"`
	SnoozeH   int    `json:"snooze_h"`
	ByRule    string `json:"by_rule"`
	FindingID string `json:"finding_id"`
}

func parseTriage(t *testing.T, out string) []triageDecision {
	t.Helper()
	var wrap struct {
		Decisions []triageDecision `json:"decisions"`
	}
	if err := json.Unmarshal([]byte(out), &wrap); err != nil {
		t.Fatalf("triage output is not JSON: %v\n%s", err, out)
	}
	return wrap.Decisions
}

func (e *replayEnv) scenario() {
	t := e.t
	cfg := filepath.Join(e.work, "devagent.yaml")

	// 1. lint: good ticket 0 errors, bad ticket exactly 1 error and non-zero exit.
	good := filepath.Join(e.work, "queue", "pending", "2026-12-24-simple-fix.md")
	bad := filepath.Join(e.work, "queue", "pending", "2026-12-24-bad-ticket.md")
	out, code := e.run("lint", good)
	e.writeOut("lint-good.txt", out)
	if code != 0 || !strings.Contains(out, "0 error(s)") {
		t.Fatalf("lint good: code=%d out=%s", code, out)
	}
	out, code = e.run("lint", bad)
	e.writeOut("lint-bad.txt", out)
	if code == 0 || !strings.Contains(out, "1 error(s)") || strings.Count(out, "ERROR [") != 1 {
		t.Fatalf("lint bad: code=%d out=%s", code, out)
	}

	// 2. run #1: simple-fix → done, scope-violation → changed, bad ticket → paused.
	out, code = e.run("run", "--config", cfg, "--now", fixedNow)
	e.writeOut("run1.json", out)
	if code != 0 {
		t.Fatalf("run1: code=%d out=%s", code, out)
	}
	var sum runSummary
	if err := json.Unmarshal([]byte(out), &sum); err != nil {
		t.Fatalf("run1 output not JSON: %v\n%s", err, out)
	}
	if sum.Processed != 2 || sum.Done != 1 || sum.Changed != 1 || sum.Failed != 0 || sum.Skipped != 0 {
		t.Fatalf("run1 summary = %+v", sum)
	}
	e.mustExist("queue/done/2026-12-24-simple-fix.md")
	e.mustExist("queue/changed/2026-12-24-scope-violation.md")
	e.mustExist("queue/paused/2026-12-24-bad-ticket.md")
	e.mustNotExist("queue/failed/2026-12-24-simple-fix.md")
	e.mustNotExist("queue/done/2026-12-24-scope-violation.md")
	pending, _ := os.ReadDir(filepath.Join(e.work, "queue", "pending"))
	if len(pending) != 0 {
		t.Errorf("pending should be empty, got %d entries", len(pending))
	}
	rep := mustRead(t, filepath.Join(e.work, "queue", "reports", "simple-fix.md"))
	for _, want := range []string{"# devagent report: simple-fix", "outcome: done", "push_status: skipped(agent-only)", "verify_runs: 1"} {
		if !strings.Contains(rep, want) {
			t.Errorf("done report missing %q:\n%s", want, rep)
		}
	}
	rep2 := mustRead(t, filepath.Join(e.work, "queue", "reports", "scope-violation.md"))
	for _, want := range []string{"outcome: changed", "other.txt:1", "outside scope"} {
		if !strings.Contains(rep2, want) {
			t.Errorf("changed report missing %q:\n%s", want, rep2)
		}
	}
	audit, err := state.OpenAudit(filepath.Join(e.work, "audit"))
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Verify(); err != nil {
		t.Fatalf("audit chain verify: %v", err)
	}
	recs, err := audit.Records()
	if err != nil {
		t.Fatal(err)
	}
	events := map[string]int{}
	for _, r := range recs {
		events[r.Event]++
	}
	for _, want := range []string{"run_start", "bad_ticket_parked", "review", "archive", "retro_record", "run_end"} {
		if events[want] == 0 {
			t.Errorf("audit missing event %q: %v", want, events)
		}
	}

	// 3. run #2: same scope violation again → recurrences=2 → gate candidate.
	e.writeTicket("scope-violation-b", "eval/fixtures/scope-violation/ticket.md.tmpl", "2026-12-24-scope-violation-b.md")
	out, code = e.run("run", "--config", cfg, "--now", fixedNow)
	e.writeOut("run2.json", out)
	if code != 0 {
		t.Fatalf("run2: code=%d out=%s", code, out)
	}
	sum = runSummary{}
	if err := json.Unmarshal([]byte(out), &sum); err != nil {
		t.Fatalf("run2 output not JSON: %v\n%s", err, out)
	}
	if sum.Processed != 1 || sum.Changed != 1 {
		t.Fatalf("run2 summary = %+v", sum)
	}
	e.mustExist("queue/changed/2026-12-24-scope-violation-b.md")
	ledger := mustRead(t, filepath.Join(e.work, "state", "retro.json"))
	if !strings.Contains(ledger, "gate-candidate") || !strings.Contains(ledger, "门禁候选") {
		t.Fatalf("gate candidate not created after second recurrence:\n%s", ledger)
	}

	// 4. triage: deterministic rules + stub judge + escalate with snooze.
	findings := filepath.Join(e.root, "eval/fixtures/triage-findings.json")
	out, code = e.run("triage", "--config", cfg, "--findings", findings, "--now", fixedNow)
	e.writeOut("triage1.json", out)
	if code != 0 {
		t.Fatalf("triage1: code=%d out=%s", code, out)
	}
	decs := parseTriage(t, out)
	if len(decs) != 4 {
		t.Fatalf("triage1 decisions = %d: %s", len(decs), out)
	}
	byID := map[string]triageDecision{}
	for _, d := range decs {
		byID[d.FindingID] = d
	}
	if d := byID["run-timeout-1"]; d.Op != "requeue" || d.ByRule == "" {
		t.Errorf("timeout decision = %+v", d)
	}
	if d := byID["run-env-1"]; d.Op != "requeue" {
		t.Errorf("env decision = %+v", d)
	}
	if d := byID["run-overload-1"]; d.Op != "escalate" || d.SnoozeH != 12 {
		t.Errorf("overload decision = %+v", d)
	}
	if d := byID["run-unknown-1"]; d.Op != "snooze" || d.ByRule != "model-stub" {
		t.Errorf("unknown decision = %+v", d)
	}
	// Second triage round: escalated + judged items are snoozed → skipped.
	out, code = e.run("triage", "--config", cfg, "--findings", findings, "--now", fixedNow)
	e.writeOut("triage2.json", out)
	if code != 0 {
		t.Fatalf("triage2: code=%d out=%s", code, out)
	}
	decs2 := parseTriage(t, out)
	if len(decs2) != 2 {
		t.Fatalf("triage2 decisions = %d: %s", len(decs2), out)
	}
	for _, d := range decs2 {
		if d.FindingID != "run-timeout-1" && d.FindingID != "run-env-1" {
			t.Errorf("unexpected triage2 decision: %+v", d)
		}
	}
	st := mustRead(t, filepath.Join(e.work, "state", "state.json"))
	if !strings.Contains(st, "overload:run-overload-1") || !strings.Contains(st, "unknown:run-unknown-1") {
		t.Errorf("state.json missing snooze entries:\n%s", st)
	}
	if err := audit.Verify(); err != nil {
		t.Fatalf("audit chain verify after triage: %v", err)
	}
}

// snapshot captures the observable outputs (excluding .git/.build internals).
func snapshot(work string) map[string][]byte {
	m := map[string][]byte{}
	_ = filepath.Walk(work, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(work, path)
		if info.IsDir() {
			switch info.Name() {
			case ".git", ".build":
				return filepath.SkipDir
			}
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		m[rel] = b
		return nil
	})
	// git history (fixed dates/env make it deterministic).
	cmd := exec.Command("git", "-C", filepath.Join(work, "repo"), "log", "--format=%H %an %ae %s")
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=tester", "GIT_AUTHOR_EMAIL=tester@example.invalid",
		"GIT_COMMITTER_NAME=tester", "GIT_COMMITTER_EMAIL=tester@example.invalid",
		"GIT_AUTHOR_DATE=2026-12-24T12:00:00+08:00", "GIT_COMMITTER_DATE=2026-12-24T12:00:00+08:00",
	)
	if out, err := cmd.Output(); err == nil {
		m["__git_log"] = out
	}
	return m
}

func compareSnapshots(t *testing.T, a, b map[string][]byte) {
	t.Helper()
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var sorted []string
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	diffs := 0
	for _, k := range sorted {
		ba, oka := a[k]
		bb, okb := b[k]
		if !oka || !okb {
			t.Errorf("snapshot key mismatch for %q (first=%v second=%v)", k, oka, okb)
			diffs++
			continue
		}
		if !bytes.Equal(ba, bb) {
			t.Errorf("snapshot differs at %q (len %d vs %d)", k, len(ba), len(bb))
			diffs++
		}
	}
	if diffs == 0 {
		t.Logf("replay snapshots identical: %d files compared", len(sorted))
	}
}

func TestReplay(t *testing.T) {
	env := newReplayEnv(t)

	env.setup()
	env.scenario()
	snap1 := snapshot(env.work)

	// Second identical run at the same path; every output must be byte-identical.
	env.setup()
	env.scenario()
	snap2 := snapshot(env.work)

	compareSnapshots(t, snap1, snap2)
}
