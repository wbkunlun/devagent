// Package runner consumes the queue once per round: lock → policy gate →
// freshness skip → load (auto-park bad tickets) → per ticket: claim → adapter
// → acceptance gate → report → independent review → archive (done/changed/
// failed). Push happens only when gates are green and push_on_green is on.
package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/wbkunlun/devagent/internal/executor"
	"github.com/wbkunlun/devagent/internal/gate"
	"github.com/wbkunlun/devagent/internal/queue"
	"github.com/wbkunlun/devagent/internal/retro"
	"github.com/wbkunlun/devagent/internal/review"
	"github.com/wbkunlun/devagent/internal/state"
	"github.com/wbkunlun/devagent/internal/ticket"
)

// Config tunes one runner instance.
type Config struct {
	VerifyBudget  int           // allowed full-gate executions per ticket (default 1)
	FreshnessSkip time.Duration // skip round when a pending file is newer than this (0 disables)
	PushOnGreen   bool          // push the repo after gates are green (default off)
	NoProxy       string        // NO_PROXY injected into child processes (default executor.DefaultNoProxy)
}

// DefaultConfig matches the skeleton defaults.
func DefaultConfig() Config {
	return Config{VerifyBudget: 1, FreshnessSkip: 60 * time.Second}
}

// ScaleTimeoutMin maps a scale to its suggested timeout in minutes.
func ScaleTimeoutMin(scale string) int {
	switch strings.ToUpper(scale) {
	case "S":
		return 45
	case "L":
		return 180
	case "XL":
		return 360
	default:
		return 90
	}
}

// Runner executes rounds.
type Runner struct {
	Queue    *queue.Queue
	Adapter  executor.Adapter
	Reviewer review.Reviewer
	Ledger   *retro.Ledger
	Audit    *state.Audit
	Clock    gate.Clock
	Policy   gate.Policy
	Trigger  gate.Trigger
	Config   Config
	Force    bool
}

// Summary reports what one round did.
type Summary struct {
	Processed int    `json:"processed"`
	Done      int    `json:"done"`
	Changed   int    `json:"changed"`
	Failed    int    `json:"failed"`
	Skipped   int    `json:"skipped"`
	Note      string `json:"note,omitempty"`
}

func (r *Runner) audit(ev string, data map[string]any) {
	if r.Audit != nil {
		_, _ = r.Audit.Append(ev, data, r.Clock.Now())
	}
}

// RunOnce performs one round.
func (r *Runner) RunOnce(ctx context.Context) (Summary, error) {
	var sum Summary
	if r.Queue == nil || r.Clock == nil {
		return sum, errors.New("runner: queue and clock are required")
	}
	if r.Policy == nil {
		r.Policy = gate.FreePolicy{}
	}
	if r.Config.VerifyBudget == 0 {
		r.Config.VerifyBudget = 1
	}

	r.audit("run_start", map[string]any{
		"argv": r.Trigger.Argv, "caller": r.Trigger.CallerChain,
	})
	effectiveNoProxy := r.Config.NoProxy
	if effectiveNoProxy == "" {
		effectiveNoProxy = executor.DefaultNoProxy
	}
	r.audit("exec_env", map[string]any{
		"no_proxy": effectiveNoProxy, "allowlist": executor.EnvAllowlist,
	})

	release, err := queue.Lock(r.Queue.Root)
	if err != nil {
		if errors.Is(err, queue.ErrLocked) {
			r.audit("run_skipped", map[string]any{"reason": "lock held"})
			sum.Skipped = 1
			sum.Note = "lock held"
			return sum, nil
		}
		return sum, err
	}
	defer release()

	if _, rerr := r.Queue.RecoverWork(); rerr != nil {
		r.audit("work_recover_error", map[string]any{"error": rerr.Error()})
	}

	pending, _ := r.Queue.CountPending()
	dec := r.Policy.Decide(r.Clock, gate.Snapshot{Pending: pending, Now: r.Clock.Now()}, r.Force)
	if !dec.Allow {
		r.audit("run_skipped", map[string]any{"reason": dec.Reason, "policy": dec.Policy})
		sum.Skipped = 1
		sum.Note = dec.Reason
		return sum, nil
	}
	if r.Config.FreshnessSkip > 0 && r.Queue.FreshnessSkip(r.Config.FreshnessSkip) {
		r.audit("run_skipped", map[string]any{"reason": "fresh pending file"})
		sum.Skipped = 1
		sum.Note = "fresh pending file"
		return sum, nil
	}

	tickets, err := r.Queue.Load()
	if err != nil {
		return sum, err
	}
	for _, t := range tickets {
		if err := r.process(ctx, t, &sum); err != nil {
			r.audit("ticket_error", map[string]any{"slug": t.Slug, "error": err.Error()})
			sum.Failed++
			sum.Processed++
		}
	}

	r.audit("run_end", map[string]any{
		"processed": sum.Processed, "done": sum.Done, "changed": sum.Changed,
		"failed": sum.Failed, "skipped": sum.Skipped,
	})
	if r.Ledger != nil {
		_ = r.Ledger.Save()
	}
	return sum, nil
}

func (r *Runner) process(ctx context.Context, t *ticket.Ticket, sum *Summary) error {
	if err := r.Queue.Claim(t); err != nil {
		return err
	}
	timeoutMin := t.TimeoutMin
	if timeoutMin <= 0 {
		timeoutMin = ScaleTimeoutMin(t.Scale)
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMin)*time.Minute)
	defer cancel()

	ws := r.Queue.WorkDir(t.Slug)
	workdir := t.Repo
	if wp, ok := r.Adapter.(executor.WorkspaceProvider); ok {
		workdir = wp.Workdir(t, ws)
	}
	base, baseErr := executor.GitHead(ctx, t.Repo)
	if baseErr != nil {
		// No diff base (e.g. a repo without commits): a later adapter commit
		// would be invisible to ChangedSince, so scope review would be blind.
		// Recorded here; enforced fail-closed below when it matters.
		r.audit("diff_base_error", map[string]any{"slug": t.Slug, "error": baseErr.Error()})
	}

	rs := executor.ExecResult{PushStatus: executor.PushSkippedAgentOnly}
	var runErr error
	if r.Adapter == nil {
		runErr = errors.New("runner: no adapter configured")
	} else if err := r.Adapter.Prepare(tctx, t, ws); err != nil {
		runErr = err
	} else {
		rs, runErr = r.Adapter.Run(tctx, t, ws)
	}
	if runErr != nil {
		rs.Done = false
		rs.Diagnosis = ""
		rs.Gaps = append(rs.Gaps, "runner: "+runErr.Error())
	}
	if err := executor.ValidateResult(rs); err != nil {
		r.audit("invariant_violation", map[string]any{"slug": t.Slug, "error": err.Error()})
		rs = executor.ExecResult{
			PushStatus: rs.PushStatus,
			VerifyRuns: rs.VerifyRuns,
			Gaps:       append(rs.Gaps, err.Error()),
		}
	}
	r.audit("exec_result", map[string]any{
		"slug": t.Slug, "done": rs.Done, "commit_sha": rs.CommitSHA, "verify_runs": rs.VerifyRuns,
	})

	gateRC, gateOut := executor.RunTestCmdIn(tctx, t, workdir)
	gateOK := gateRC == 0
	rs.VerifyRuns++
	if rs.VerifyRuns > r.Config.VerifyBudget {
		r.audit("verify_budget_warn", map[string]any{
			"slug": t.Slug, "verify_runs": rs.VerifyRuns, "budget": r.Config.VerifyBudget,
		})
	}

	changed, diff, diffErr := executor.ChangedSince(ctx, workdir, base)
	// Cleanup after diff extraction: CliAdapter removes the worktree here, the
	// diff and changed files are already captured for review/archive.
	if r.Adapter != nil {
		if cerr := r.Adapter.Cleanup(context.Background(), ws); cerr != nil {
			r.audit("cleanup_error", map[string]any{"slug": t.Slug, "error": cerr.Error()})
		}
	}
	reportPath := r.reportPath(t)

	// Fail closed when the diff cannot be verified: the scope whitelist is the
	// reviewer's main signal, so a ticket whose changes are invisible to the
	// diff must never be archived as done.
	if diffErr != nil || (baseErr != nil && rs.CommitSHA != "") {
		if diffErr != nil {
			r.audit("diff_error", map[string]any{"slug": t.Slug, "error": diffErr.Error()})
			rs.Gaps = append(rs.Gaps, "diff extraction: "+diffErr.Error())
		} else {
			r.audit("diff_base_missing", map[string]any{"slug": t.Slug})
			rs.Gaps = append(rs.Gaps, "adapter committed but no diff base exists — scope unverifiable")
		}
		r.writeReport(t, rs, "failed", "diff could not be verified", changed, nil, reportPath)
		rs.Evidence = reportPath
		if err := r.Queue.Fail(t, rs); err != nil {
			return err
		}
		sum.Failed++
		sum.Processed++
		return nil
	}

	if !rs.Done || !gateOK {
		reason := "executor not done"
		if rs.Done {
			reason = "acceptance gate failed"
			rs.Gaps = append(rs.Gaps, fmt.Sprintf("gate rc=%d: %s", gateRC, strings.TrimSpace(gateOut)))
		}
		r.writeReport(t, rs, "failed", reason, changed, nil, reportPath)
		rs.Evidence = reportPath
		if err := r.Queue.Fail(t, rs); err != nil {
			return err
		}
		sum.Failed++
		sum.Processed++
		return nil
	}

	// Preliminary report so the reviewer can verify it exists and carries the slug.
	r.writeReport(t, rs, "pending-review", "", changed, nil, reportPath)
	rs.Evidence = reportPath

	verdict := review.VerdictApprove
	var findings []review.ReviewFinding
	if r.Reviewer != nil {
		in := review.ReviewInput{
			Ticket: t, Diff: diff, ChangedFiles: changed, Report: reportPath, AuditRef: r.auditRef(),
		}
		res, err := r.Reviewer.Review(tctx, in)
		if err != nil {
			rs.Gaps = append(rs.Gaps, "review error: "+err.Error())
			r.writeReport(t, rs, "failed", "review error", changed, nil, reportPath)
			if aerr := r.Queue.Fail(t, rs); aerr != nil {
				return aerr
			}
			sum.Failed++
			sum.Processed++
			return nil
		}
		verdict = res.Verdict
		findings = res.Findings
		r.audit("review", map[string]any{
			"slug": t.Slug, "verdict": string(verdict), "findings": len(findings), "reviewer": res.Reviewer,
		})
		// Every finding goes to the ledger — approve != zero findings.
		if len(findings) > 0 && r.Ledger == nil {
			r.audit("findings_dropped", map[string]any{"slug": t.Slug, "count": len(findings)})
		}
		before := 0
		if r.Ledger != nil {
			before = len(r.Ledger.GateCandidates())
		}
		for _, f := range findings {
			if r.Ledger == nil {
				break
			}
			item, rerr := r.Ledger.Record(retro.Finding{
				Kind: "review", Issue: f.Issue, Loc: f.Loc, Severity: f.Severity, Suggestion: f.Suggestion,
			})
			if rerr != nil {
				r.audit("retro_error", map[string]any{"slug": t.Slug, "error": rerr.Error()})
				continue
			}
			r.audit("retro_record", map[string]any{
				"slug": t.Slug, "item": item.ID, "recurrences": item.Recurrences,
			})
		}
		if r.Ledger != nil {
			if after := len(r.Ledger.GateCandidates()); after > before {
				r.audit("gate_candidate", map[string]any{"slug": t.Slug, "count": after})
			}
			_ = r.Ledger.Save()
		}
	}

	switch verdict {
	case review.VerdictApprove:
		if r.Config.PushOnGreen && rs.PushStatus == executor.PushSkippedAgentOnly {
			rs.PushStatus = r.push(ctx, t, workdir)
			r.audit("push", map[string]any{"slug": t.Slug, "status": rs.PushStatus})
		}
		r.writeReport(t, rs, "done", "", changed, findings, reportPath)
		if err := r.Queue.Done(t, rs); err != nil {
			return err
		}
		sum.Done++
	case review.VerdictRequestChanges:
		r.writeReport(t, rs, "changed", "review requested changes", changed, findings, reportPath)
		if err := r.Queue.Changed(t, rs, "review request_changes"); err != nil {
			return err
		}
		sum.Changed++
	default:
		r.audit("review_invalid_verdict", map[string]any{"slug": t.Slug, "verdict": string(verdict)})
		r.writeReport(t, rs, "failed", "invalid review verdict", changed, findings, reportPath)
		if err := r.Queue.Fail(t, rs); err != nil {
			return err
		}
		sum.Failed++
	}
	sum.Processed++
	return nil
}

func (r *Runner) auditRef() string {
	if r.Audit != nil {
		return r.Audit.Path()
	}
	return ""
}

func (r *Runner) reportPath(t *ticket.Ticket) string {
	return filepath.Join(r.Queue.ReportsDir(), t.Slug+".md")
}

func (r *Runner) writeReport(t *ticket.Ticket, rs executor.ExecResult, outcome, note string, changed []string, findings []review.ReviewFinding, path string) {
	timeout := t.TimeoutMin
	if timeout <= 0 {
		timeout = ScaleTimeoutMin(t.Scale)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# devagent report: %s\n\n", t.Slug)
	fmt.Fprintf(&b, "- slug: %s\n", t.Slug)
	fmt.Fprintf(&b, "- title: %s\n", t.Title)
	fmt.Fprintf(&b, "- scale: %s (timeout_min: %d)\n", t.Scale, timeout)
	fmt.Fprintf(&b, "- outcome: %s\n", outcome)
	if note != "" {
		fmt.Fprintf(&b, "- note: %s\n", note)
	}
	fmt.Fprintf(&b, "- done: %v\n", rs.Done)
	fmt.Fprintf(&b, "- commit_sha: %s\n", rs.CommitSHA)
	fmt.Fprintf(&b, "- push_status: %s\n", rs.PushStatus)
	fmt.Fprintf(&b, "- verify_runs: %d\n", rs.VerifyRuns)
	fmt.Fprintf(&b, "- evidence: %s\n", rs.Evidence)
	if len(rs.Gaps) > 0 {
		b.WriteString("- gaps:\n")
		for _, g := range rs.Gaps {
			fmt.Fprintf(&b, "  - %s\n", g)
		}
	}
	if len(changed) > 0 {
		b.WriteString("- changed_files:\n")
		for _, c := range changed {
			fmt.Fprintf(&b, "  - %s\n", c)
		}
	}
	if len(findings) > 0 {
		b.WriteString("\n## Review findings\n")
		for _, f := range findings {
			fmt.Fprintf(&b, "- [%s] %s — %s\n", f.Severity, f.Loc, f.Issue)
		}
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		r.audit("report_error", map[string]any{"slug": t.Slug, "error": err.Error()})
	}
}

func (r *Runner) push(ctx context.Context, t *ticket.Ticket, dir string) string {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "push")
	cmd.Env = executor.SafeEnv(r.Config.NoProxy)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if i := strings.IndexByte(msg, '\n'); i >= 0 {
			msg = msg[:i]
		}
		if msg == "" {
			msg = err.Error()
		}
		return "failed: " + msg
	}
	return "ok"
}
