package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wbkunlun/devagent/internal/executor"
	"github.com/wbkunlun/devagent/internal/gate"
	"github.com/wbkunlun/devagent/internal/queue"
	"github.com/wbkunlun/devagent/internal/retro"
	"github.com/wbkunlun/devagent/internal/review"
	"github.com/wbkunlun/devagent/internal/state"
	"github.com/wbkunlun/devagent/internal/ticket"
)

var fixedNow = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func gitRun(t *testing.T, dir string, args ...string) string {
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

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("teh file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The host's git init template drops a .build/ artifact; ignore it so the
	// fixture repo stays clean (as any real repo would).
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".build/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", ".")
	gitRun(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func ticketMD(repo, title, scope, testCmd string) string {
	return "---\n" +
		"title: " + title + "\n" +
		"repo: " + repo + "\n" +
		"test_cmd: " + testCmd + "\n" +
		"scope: " + scope + "\n" +
		"priority: 4\n" +
		"team: off\n" +
		"scale: S\n" +
		"created: 2026-12-24\n" +
		"---\n\n## 需求描述\n修复。\n\n## 验收标准\n- [ ] 检查通过\n\n### 不做\n- 不改 A\n- 不改 B\n"
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "adapter.sh")
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

const fixScript = `#!/bin/bash
set -e
cd "${DEVAGENT_REPO}"
printf 'the file %s\n' "${DEVAGENT_TICKET_SLUG}" > README.md
export GIT_AUTHOR_DATE='2026-12-24T12:00:00+08:00' GIT_COMMITTER_DATE='2026-12-24T12:00:00+08:00'
git add README.md
git -c user.name=devagent -c user.email=devagent@example.invalid commit -q -m 'fix: typo'
`

type harness struct {
	t      *testing.T
	repo   string
	q      *queue.Queue
	audit  *state.Audit
	ledger *retro.Ledger
	clk    *gate.FakeClock
	r      *Runner
}

func newHarness(t *testing.T, repo, script string) *harness {
	t.Helper()
	h := &harness{t: t, repo: repo, clk: gate.NewFakeClock(fixedNow)}
	audit, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q, err := queue.Open(t.TempDir(), h.clk.Now, audit)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := retro.Open(filepath.Join(t.TempDir(), "retro.json"), h.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	h.audit, h.q, h.ledger = audit, q, ledger
	h.r = &Runner{
		Queue:    q,
		Adapter:  &executor.ScriptAdapter{Script: script},
		Reviewer: review.NewStubReviewer(audit),
		Ledger:   ledger,
		Audit:    audit,
		Clock:    h.clk,
		Policy:   gate.FreePolicy{},
		Trigger:  gate.Trigger{Argv: []string{"devagent", "run"}, CallerChain: "test"},
		Config:   Config{VerifyBudget: 1},
	}
	return h
}

func (h *harness) addPending(name, content string) string {
	h.t.Helper()
	p := filepath.Join(h.q.Root, "pending", name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *harness) events() map[string]int {
	recs, err := h.audit.Records()
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[string]int{}
	for _, r := range recs {
		out[r.Event]++
	}
	return out
}

func TestRunOnceHappyPathAndAudit(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, fixScript))
	h.addPending("2026-12-24-simple-fix.md", ticketMD(repo, "修复 README 拼写", "README.md", `grep -q "the file" README.md`))

	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Processed != 1 || sum.Done != 1 || sum.Changed != 0 || sum.Failed != 0 {
		t.Errorf("summary = %+v", sum)
	}
	if _, err := os.Stat(filepath.Join(h.q.Root, "done", "2026-12-24-simple-fix.md")); err != nil {
		t.Errorf("done ticket missing: %v", err)
	}
	rep, err := os.ReadFile(filepath.Join(h.q.Root, "reports", "simple-fix.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# devagent report: simple-fix", "outcome: done", "verify_runs: 1", "push_status: skipped(agent-only)"} {
		if !strings.Contains(string(rep), want) {
			t.Errorf("report missing %q:\n%s", want, rep)
		}
	}
	if err := h.audit.Verify(); err != nil {
		t.Fatalf("audit chain: %v", err)
	}
	ev := h.events()
	for _, want := range []string{"run_start", "exec_result", "review", "archive", "run_end"} {
		if ev[want] == 0 {
			t.Errorf("audit missing event %q: %v", want, ev)
		}
	}
	if ev["verify_budget_warn"] != 0 {
		t.Errorf("no budget warn expected on happy path")
	}
	// Lock released: a second empty round runs cleanly.
	sum2, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum2.Processed != 0 || sum2.Done != 0 {
		t.Errorf("empty round summary = %+v", sum2)
	}
}

func TestScopeViolationArchivesChangedAndRecordsLedger(t *testing.T) {
	repo := newRepo(t)
	script := writeScript(t, `#!/bin/bash
set -e
cd "${DEVAGENT_REPO}"
printf 'changed\n' > README.md
printf 'extra\n' > other.txt
export GIT_AUTHOR_DATE='2026-12-24T12:00:00+08:00' GIT_COMMITTER_DATE='2026-12-24T12:00:00+08:00'
git add README.md other.txt
git -c user.name=devagent -c user.email=devagent@example.invalid commit -q -m 'chore: out of scope'
`)
	h := newHarness(t, repo, script)
	h.addPending("2026-12-24-scope-violation.md", ticketMD(repo, "越界改动样本", "README.md", "test -f other.txt"))

	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Processed != 1 || sum.Changed != 1 || sum.Done != 0 {
		t.Errorf("summary = %+v", sum)
	}
	if _, err := os.Stat(filepath.Join(h.q.Root, "changed", "2026-12-24-scope-violation.md")); err != nil {
		t.Errorf("changed ticket missing: %v", err)
	}
	items := h.ledger.GateCandidates()
	if len(h.ledger.Items) != 1 || len(items) != 0 {
		t.Fatalf("ledger after 1 finding = %+v", h.ledger.Items)
	}
	if h.ledger.Items[0].Status != retro.StatusOpen || h.ledger.Items[0].Recurrences != 1 {
		t.Errorf("ledger item = %+v", h.ledger.Items[0])
	}
	rep, _ := os.ReadFile(filepath.Join(h.q.Root, "reports", "scope-violation.md"))
	if !strings.Contains(string(rep), "outcome: changed") || !strings.Contains(string(rep), "other.txt") {
		t.Errorf("report should mention changed outcome and finding:\n%s", rep)
	}
	ev := h.events()
	if ev["retro_record"] != 1 {
		t.Errorf("retro_record events = %d", ev["retro_record"])
	}
}

func TestRecurrenceCreatesGateCandidate(t *testing.T) {
	repo := newRepo(t)
	script := writeScript(t, `#!/bin/bash
set -e
cd "${DEVAGENT_REPO}"
printf 'changed %s\n' "${DEVAGENT_TICKET_SLUG}" > README.md
printf 'extra %s\n' "${DEVAGENT_TICKET_SLUG}" > other.txt
export GIT_AUTHOR_DATE='2026-12-24T12:00:00+08:00' GIT_COMMITTER_DATE='2026-12-24T12:00:00+08:00'
git add README.md other.txt
git -c user.name=devagent -c user.email=devagent@example.invalid commit -q -m 'chore: out of scope'
`)
	h := newHarness(t, repo, script)
	h.addPending("2026-12-24-scope-a.md", ticketMD(repo, "越界样本一", "README.md", "test -f other.txt"))
	h.addPending("2026-12-24-scope-b.md", ticketMD(repo, "越界样本二", "README.md", "test -f other.txt"))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Changed != 2 {
		t.Fatalf("summary = %+v", sum)
	}
	// Same finding class recorded twice → gate candidate appears.
	cands := h.ledger.GateCandidates()
	if len(cands) != 1 {
		t.Fatalf("gate candidates = %+v", h.ledger.Items)
	}
	if !strings.HasPrefix(cands[0].Title, "门禁候选: ") {
		t.Errorf("gate candidate title = %q", cands[0].Title)
	}
	if h.events()["gate_candidate"] != 1 {
		t.Errorf("gate_candidate audit event missing: %v", h.events())
	}
}

func TestAdapterNotDoneFails(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, "#!/bin/bash\nexit 1\n"))
	h.addPending("2026-12-24-fail.md", ticketMD(repo, "失败样本", "README.md", "true"))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Failed != 1 || sum.Done != 0 {
		t.Errorf("summary = %+v", sum)
	}
	if _, err := os.Stat(filepath.Join(h.q.Root, "failed", "2026-12-24-fail.md")); err != nil {
		t.Errorf("failed ticket missing: %v", err)
	}
	rep, _ := os.ReadFile(filepath.Join(h.q.Root, "reports", "fail.md"))
	if !strings.Contains(string(rep), "outcome: failed") || !strings.Contains(string(rep), "executor not done") {
		t.Errorf("report = %s", rep)
	}
}

func TestGateFailureArchivesFailed(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, "#!/bin/bash\nexit 0\n"))
	h.addPending("2026-12-24-gate.md", ticketMD(repo, "门禁失败样本", "README.md", `grep -q "the file" README.md`))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Failed != 1 {
		t.Errorf("summary = %+v", sum)
	}
	rep, _ := os.ReadFile(filepath.Join(h.q.Root, "reports", "gate.md"))
	if !strings.Contains(string(rep), "acceptance gate failed") || !strings.Contains(string(rep), "gate rc=1") {
		t.Errorf("report = %s", rep)
	}
}

type fakeAdapter struct {
	res        executor.ExecResult
	runErr     error
	prepareErr error
}

func (f *fakeAdapter) Prepare(context.Context, *ticket.Ticket, string) error { return f.prepareErr }
func (f *fakeAdapter) Run(context.Context, *ticket.Ticket, string) (executor.ExecResult, error) {
	return f.res, f.runErr
}
func (f *fakeAdapter) Cleanup(context.Context, string) error { return nil }

func TestVerifyBudgetWarn(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, "")
	h.r.Adapter = &fakeAdapter{res: executor.ExecResult{Done: true, VerifyRuns: 1, PushStatus: executor.PushSkippedAgentOnly}}
	h.addPending("2026-12-24-budget.md", ticketMD(repo, "预算样本", "README.md", "true"))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Done != 1 {
		t.Fatalf("summary = %+v", sum)
	}
	if h.events()["verify_budget_warn"] != 1 {
		t.Errorf("verify_budget_warn missing: %v", h.events())
	}
	rep, _ := os.ReadFile(filepath.Join(h.q.Root, "reports", "budget.md"))
	if !strings.Contains(string(rep), "verify_runs: 2") {
		t.Errorf("report verify_runs wrong:\n%s", rep)
	}
}

func TestInvariantViolationIsCaught(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, "")
	h.r.Adapter = &fakeAdapter{res: executor.ExecResult{Done: false, Diagnosis: "should not be here", PushStatus: executor.PushSkippedAgentOnly}}
	h.addPending("2026-12-24-inv.md", ticketMD(repo, "不变量样本", "README.md", "true"))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Failed != 1 {
		t.Errorf("summary = %+v", sum)
	}
	if h.events()["invariant_violation"] != 1 {
		t.Errorf("invariant_violation missing: %v", h.events())
	}
}

func TestAdapterErrors(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, "")
	h.r.Adapter = nil
	h.addPending("2026-12-24-noadapter.md", ticketMD(repo, "无适配器样本", "README.md", "true"))
	sum, _ := h.r.RunOnce(context.Background())
	if sum.Failed != 1 {
		t.Errorf("nil adapter should fail: %+v", sum)
	}

	h2 := newHarness(t, repo, "")
	h2.r.Adapter = &fakeAdapter{prepareErr: errors.New("prepare boom")}
	h2.addPending("2026-12-24-prep.md", ticketMD(repo, "准备失败样本", "README.md", "true"))
	sum2, _ := h2.r.RunOnce(context.Background())
	if sum2.Failed != 1 {
		t.Errorf("prepare error should fail: %+v", sum2)
	}

	h3 := newHarness(t, repo, "")
	h3.r.Adapter = &fakeAdapter{runErr: errors.New("run boom")}
	h3.addPending("2026-12-24-runerr.md", ticketMD(repo, "运行失败样本", "README.md", "true"))
	sum3, _ := h3.r.RunOnce(context.Background())
	if sum3.Failed != 1 {
		t.Errorf("run error should fail: %+v", sum3)
	}
	rep, _ := os.ReadFile(filepath.Join(h3.q.Root, "reports", "runerr.md"))
	if !strings.Contains(string(rep), "run boom") {
		t.Errorf("gap should mention the run error:\n%s", rep)
	}
}

type failingCleanupAdapter struct {
	fakeAdapter
}

func (f *failingCleanupAdapter) Cleanup(context.Context, string) error {
	return errors.New("cleanup boom")
}

func TestCleanupErrorAudited(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, "")
	h.r.Adapter = &failingCleanupAdapter{fakeAdapter: fakeAdapter{res: executor.ExecResult{Done: true, PushStatus: executor.PushSkippedAgentOnly}}}
	h.addPending("2026-12-24-cleanup.md", ticketMD(repo, "清理失败样本", "README.md", "true"))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Done != 1 {
		t.Fatalf("summary = %+v", sum)
	}
	if h.events()["cleanup_error"] != 1 {
		t.Errorf("cleanup_error audit missing: %v", h.events())
	}
}

type fakeReviewer struct {
	res review.ReviewResult
	err error
}

func (f *fakeReviewer) Review(context.Context, review.ReviewInput) (review.ReviewResult, error) {
	return f.res, f.err
}

func TestReviewVerdictPaths(t *testing.T) {
	repo := newRepo(t)
	// request_changes
	h := newHarness(t, repo, writeScript(t, fixScript))
	h.r.Reviewer = &fakeReviewer{res: review.ReviewResult{
		Verdict: review.VerdictRequestChanges, Reviewer: "fake",
		Findings: []review.ReviewFinding{{Severity: "blocking", Loc: "README.md:1", Issue: "style"}},
	}}
	h.addPending("2026-12-24-fakechange.md", ticketMD(repo, "假审变革样本", "README.md", `grep -q "the file" README.md`))
	sum, _ := h.r.RunOnce(context.Background())
	if sum.Changed != 1 {
		t.Errorf("request_changes should archive changed: %+v", sum)
	}
	if len(h.ledger.Items) != 1 {
		t.Errorf("finding should be recorded to ledger")
	}

	// invalid verdict → failed
	h2 := newHarness(t, repo, writeScript(t, fixScript))
	h2.r.Reviewer = &fakeReviewer{res: review.ReviewResult{Verdict: review.Verdict("weird"), Reviewer: "fake"}}
	h2.addPending("2026-12-24-badverdict.md", ticketMD(repo, "怪裁决样本", "README.md", `grep -q "the file" README.md`))
	sum2, _ := h2.r.RunOnce(context.Background())
	if sum2.Failed != 1 {
		t.Errorf("invalid verdict should fail: %+v", sum2)
	}
	if h2.events()["review_invalid_verdict"] != 1 {
		t.Errorf("review_invalid_verdict missing")
	}

	// reviewer error → failed
	h3 := newHarness(t, repo, writeScript(t, fixScript))
	h3.r.Reviewer = &fakeReviewer{err: errors.New("reviewer down")}
	h3.addPending("2026-12-24-reverr.md", ticketMD(repo, "审查报错样本", "README.md", `grep -q "the file" README.md`))
	sum3, _ := h3.r.RunOnce(context.Background())
	if sum3.Failed != 1 {
		t.Errorf("review error should fail: %+v", sum3)
	}
}

func TestLockHeldSkips(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, fixScript))
	h.addPending("2026-12-24-locked.md", ticketMD(repo, "锁样本", "README.md", `grep -q "the file" README.md`))
	release, err := queue.Lock(h.q.Root)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Skipped != 1 || sum.Note != "lock held" || sum.Processed != 0 {
		t.Errorf("locked summary = %+v", sum)
	}
	release()
	sum2, err := h.r.RunOnce(context.Background())
	if err != nil || sum2.Done != 1 {
		t.Errorf("after release: %+v %v", sum2, err)
	}
}

func TestWindowPolicySkipAndForce(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, fixScript))
	h.r.Policy = gate.WindowPolicy{W: gate.Window{StartHM: 900, EndHM: 1200}}
	h.addPending("2026-12-24-window.md", ticketMD(repo, "窗口样本", "README.md", `grep -q "the file" README.md`))
	// fixedNow is 12:00 UTC → outside 09:00-12:00 window.
	sum, _ := h.r.RunOnce(context.Background())
	if sum.Skipped != 1 || sum.Note != "outside window" {
		t.Errorf("window deny summary = %+v", sum)
	}
	h.r.Force = true
	sum2, _ := h.r.RunOnce(context.Background())
	if sum2.Done != 1 {
		t.Errorf("force should allow: %+v", sum2)
	}
}

func TestFreshnessSkipRunner(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, fixScript))
	h.r.Config.FreshnessSkip = time.Minute
	p := h.addPending("2026-12-24-fresh.md", ticketMD(repo, "新鲜样本", "README.md", `grep -q "the file" README.md`))
	fresh := fixedNow.Add(-10 * time.Second)
	_ = os.Chtimes(p, fresh, fresh)
	sum, _ := h.r.RunOnce(context.Background())
	if sum.Skipped != 1 || sum.Note != "fresh pending file" {
		t.Errorf("freshness skip summary = %+v", sum)
	}
	old := fixedNow.Add(-2 * time.Hour)
	_ = os.Chtimes(p, old, old)
	sum2, _ := h.r.RunOnce(context.Background())
	if sum2.Done != 1 {
		t.Errorf("old file should be processed: %+v", sum2)
	}
}

func TestBadTicketParkedOnLoad(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, fixScript))
	bad := strings.Replace(ticketMD(repo, "坏单", "README.md", "true"), "- [ ] 检查通过\n", "没有勾选项\n", 1)
	h.addPending("2026-12-24-bad.md", bad)
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Processed != 0 {
		t.Errorf("bad ticket must not be processed: %+v", sum)
	}
	if _, err := os.Stat(filepath.Join(h.q.Root, "paused", "2026-12-24-bad.md")); err != nil {
		t.Errorf("bad ticket not parked: %v", err)
	}
	if h.events()["bad_ticket_parked"] != 1 {
		t.Errorf("bad_ticket_parked missing")
	}
}

func TestPushOnGreen(t *testing.T) {
	repo := newRepo(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	cmd := exec.Command("git", "init", "-q", "--bare", remote)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bare init: %v %s", err, out)
	}
	gitRun(t, repo, "remote", "add", "origin", remote)
	gitRun(t, repo, "push", "-q", "-u", "origin", "HEAD")

	h := newHarness(t, repo, writeScript(t, fixScript))
	h.r.Config.PushOnGreen = true
	h.addPending("2026-12-24-push.md", ticketMD(repo, "推送样本", "README.md", `grep -q "the file" README.md`))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Done != 1 {
		t.Fatalf("summary = %+v", sum)
	}
	ev := h.events()
	if ev["push"] != 1 {
		t.Errorf("push event missing: %v", ev)
	}
	recs, _ := h.audit.Records()
	pushed := false
	for _, r := range recs {
		if r.Event == "push" && r.Data["status"] == "ok" {
			pushed = true
		}
	}
	if !pushed {
		t.Errorf("push status should be ok")
	}

	// Push failure: remote path disappears — archive still done, status failed.
	h2 := newHarness(t, repo, writeScript(t, fixScript))
	h2.r.Config.PushOnGreen = true
	_ = os.RemoveAll(remote)
	// Re-add a broken remote so push fails.
	gitRun(t, repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	h2.addPending("2026-12-24-pushfail.md", ticketMD(repo, "推送失败样本", "README.md", `grep -q "the file" README.md`))
	sum2, err := h2.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum2.Done != 1 {
		t.Errorf("push failure must not block done: %+v", sum2)
	}
	recs2, _ := h2.audit.Records()
	failedPush := false
	for _, r := range recs2 {
		if r.Event == "push" {
			if s, _ := r.Data["status"].(string); strings.HasPrefix(s, "failed:") {
				failedPush = true
			}
		}
	}
	if !failedPush {
		t.Errorf("push failure status not recorded: %v", h2.events())
	}
}

func TestScaleTimeoutMin(t *testing.T) {
	if ScaleTimeoutMin("S") != 45 || ScaleTimeoutMin("M") != 90 || ScaleTimeoutMin("L") != 180 || ScaleTimeoutMin("XL") != 360 || ScaleTimeoutMin("s") != 45 || ScaleTimeoutMin("?") != 90 {
		t.Errorf("ScaleTimeoutMin table wrong")
	}
	if DefaultConfig().VerifyBudget != 1 || DefaultConfig().FreshnessSkip != 60*time.Second {
		t.Errorf("DefaultConfig wrong")
	}
}

func TestRunOnceRequiresQueueAndClock(t *testing.T) {
	if _, err := (&Runner{}).RunOnce(context.Background()); err == nil {
		t.Error("missing queue/clock must error")
	}
}

func TestTicketTimeoutOverride(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, fixScript))
	md := ticketMD(repo, "超时覆盖样本", "README.md", `grep -q "the file" README.md`)
	md = strings.Replace(md, "scale: S", "scale: S\ntimeout_min: 7", 1)
	h.addPending("2026-12-24-timeout.md", md)
	if sum, err := h.r.RunOnce(context.Background()); err != nil || sum.Done != 1 {
		t.Fatalf("run failed: %+v %v", sum, err)
	}
	rep, _ := os.ReadFile(filepath.Join(h.q.Root, "reports", "timeout.md"))
	if !strings.Contains(string(rep), "timeout_min: 7") {
		t.Errorf("timeout override not in report:\n%s", rep)
	}
}

func TestApproveWithFindingsRecordsLedger(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, fixScript))
	h.r.Reviewer = &fakeReviewer{res: review.ReviewResult{
		Verdict: review.VerdictApprove, Reviewer: "fake",
		Findings: []review.ReviewFinding{{Severity: "minor", Loc: "README.md:1", Issue: "wording nit"}},
	}}
	h.addPending("2026-12-24-approve-finding.md", ticketMD(repo, "通过带发现样本", "README.md", `grep -q "the file" README.md`))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Done != 1 {
		t.Fatalf("approve with findings should archive done: %+v", sum)
	}
	if len(h.ledger.Items) != 1 || h.ledger.Items[0].Status != retro.StatusOpen {
		t.Errorf("approve+findings must still record the finding: %+v", h.ledger.Items)
	}
	if h.events()["retro_record"] != 1 {
		t.Errorf("retro_record missing")
	}
}

func TestFindingsDroppedWarnWhenLedgerMissing(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, fixScript))
	h.r.Ledger = nil
	h.r.Reviewer = &fakeReviewer{res: review.ReviewResult{
		Verdict: review.VerdictApprove, Reviewer: "fake",
		Findings: []review.ReviewFinding{{Severity: "minor", Loc: "README.md:1", Issue: "dropped finding"}},
	}}
	h.addPending("2026-12-24-dropped.md", ticketMD(repo, "发现丢失样本", "README.md", `grep -q "the file" README.md`))
	if sum, err := h.r.RunOnce(context.Background()); err != nil || sum.Done != 1 {
		t.Fatalf("run: %+v %v", sum, err)
	}
	if h.events()["findings_dropped"] != 1 {
		t.Errorf("findings_dropped WARN event missing: %v", h.events())
	}
}

func TestWorkRecoveredOnNextRound(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, writeScript(t, fixScript))
	// Simulate a previous crash: the ticket was claimed to work/ but never archived.
	left := ticketMD(repo, "残留恢复样本", "README.md", `grep -q "the file" README.md`)
	if err := os.WriteFile(filepath.Join(h.q.Root, "work", "2026-12-24-leftover.md"), []byte(left), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Done != 1 || sum.Processed != 1 {
		t.Fatalf("leftover ticket should be recovered and processed: %+v", sum)
	}
	if _, err := os.Stat(filepath.Join(h.q.Root, "done", "2026-12-24-leftover.md")); err != nil {
		t.Errorf("recovered ticket not archived to done/: %v", err)
	}
	if h.events()["work_recovered"] != 1 {
		t.Errorf("work_recovered event missing: %v", h.events())
	}
}

type workspaceFakeAdapter struct {
	fakeAdapter
	dir string
}

func (w *workspaceFakeAdapter) Workdir(*ticket.Ticket, string) string { return w.dir }

func TestRunnerUsesAdapterWorkspaceDir(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, "")
	// A real git worktree: the gate and the change detection must both run
	// here, so the report's changed_files prove the workspace path (a plain
	// temp dir would now fail the ticket as diff-unverifiable).
	workdir := filepath.Join(t.TempDir(), "wt")
	gitRun(t, repo, "worktree", "add", "--detach", workdir, "HEAD")
	if err := os.WriteFile(filepath.Join(workdir, "marker.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.r.Adapter = &workspaceFakeAdapter{
		fakeAdapter: fakeAdapter{res: executor.ExecResult{Done: true, PushStatus: executor.PushSkippedAgentOnly}},
		dir:         workdir,
	}
	h.addPending("2026-12-24-ws.md", ticketMD(repo, "工作目录样本", "marker.txt", "test -f marker.txt"))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Done != 1 {
		t.Fatalf("gate should pass in adapter workdir, summary=%+v", sum)
	}
	rep, _ := os.ReadFile(filepath.Join(h.q.Root, "reports", "ws.md"))
	if !strings.Contains(string(rep), "marker.txt") {
		t.Errorf("changed_files must come from the adapter workdir:\n%s", rep)
	}
}

// TestDiffUnverifiableFailsClosed: when the diff base is missing (repo
// without commits) and the adapter still reports a commit, scope review
// would be blind — the ticket must fail, not archive as done.
func TestDiffUnverifiableFailsClosed(t *testing.T) {
	repo := t.TempDir()
	gitRun(t, repo, "init", "-q", "-b", "main")
	h := newHarness(t, repo, writeScript(t, fixScript))
	h.addPending("2026-12-24-nobase.md", ticketMD(repo, "无基线样本", "README.md", "true"))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Failed != 1 || sum.Done != 0 {
		t.Fatalf("unverifiable diff must fail the ticket: %+v", sum)
	}
	if _, err := os.Stat(filepath.Join(h.q.Root, "failed", "2026-12-24-nobase.md")); err != nil {
		t.Errorf("failed ticket missing: %v", err)
	}
	if h.events()["diff_base_missing"] != 1 {
		t.Errorf("diff_base_missing audit missing: %v", h.events())
	}
}

func runnerWriteFakeAgent(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fake-agent.sh")
	if err := os.WriteFile(p, []byte("#!/bin/bash\nset -euo pipefail\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

const runnerFakeAgentBody = `cat >/dev/null   # consume stdin prompt
printf 'the file\n' > README.md
export GIT_AUTHOR_DATE='2026-12-24T12:00:00+08:00' GIT_COMMITTER_DATE='2026-12-24T12:00:00+08:00'
git add README.md
git -c user.name=devagent -c user.email=devagent@example.invalid commit -q -m 'fix: typo'
echo TASK_OK
`

func TestRunnerWithCliAdapterEndToEnd(t *testing.T) {
	repo := newRepo(t)
	h := newHarness(t, repo, "")
	agent := runnerWriteFakeAgent(t, runnerFakeAgentBody)
	h.r.Adapter = &executor.CliAdapter{Command: []string{"/bin/bash", agent}}
	h.addPending("2026-12-24-cli-e2e.md", ticketMD(repo, "CLI 端到端样本", "README.md", `grep -q "the file" README.md`))
	sum, err := h.r.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Done != 1 || sum.Processed != 1 {
		t.Fatalf("summary = %+v", sum)
	}
	if _, err := os.Stat(filepath.Join(h.q.Root, "done", "2026-12-24-cli-e2e.md")); err != nil {
		t.Errorf("done ticket missing: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "README.md")); !strings.Contains(string(b), "teh file") {
		t.Errorf("main checkout changed — worktree isolation broken")
	}
	sha := gitRun(t, repo, "rev-parse", "devagent/cli-e2e")
	if sha == "" {
		t.Errorf("branch devagent/cli-e2e missing")
	}
	rep, _ := os.ReadFile(filepath.Join(h.q.Root, "reports", "cli-e2e.md"))
	if !strings.Contains(string(rep), "outcome: done") || !strings.Contains(string(rep), "README.md") {
		t.Errorf("report = %s", rep)
	}
}
