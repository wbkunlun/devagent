// Package executor defines the Adapter interface a runner uses to execute one
// ticket, plus the skeleton's ScriptAdapter (runs a configured script and
// asserts its exit code). CliAdapter is a placeholder for a real coding-agent
// CLI adapter.
package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wbkunlun/devagent/internal/ticket"
)

// ExecResult is what an adapter reports about one execution.
//
// Honest-boundary invariant: when Done is false, Diagnosis must be empty
// (see ValidateResult). Put failure details in Gaps/Evidence instead.
type ExecResult struct {
	Done       bool     // true only when the adapter believes the task was carried out
	CommitSHA  string   // repo HEAD after the run (if any)
	PushStatus string   // "skipped(agent-only)" | "ok" | "failed: <reason>"
	VerifyRuns int      // full-gate executions reported by the adapter (runner adds its own)
	Diagnosis  string   // must stay empty when Done=false
	Gaps       []string // explicitly unknown / unfinished items
	Evidence   string   // path to a log or report artifact
}

// PushSkippedAgentOnly is the default: the executor did not push; the runner
// decides whether a push happens after gates are green.
const PushSkippedAgentOnly = "skipped(agent-only)"

// ErrNotImplemented marks adapter placeholders.
var ErrNotImplemented = errors.New("executor: adapter not implemented in skeleton")

// ValidateResult enforces the honest-boundary invariant.
func ValidateResult(r ExecResult) error {
	if !r.Done && strings.TrimSpace(r.Diagnosis) != "" {
		return errors.New("executor: invariant violated: Done=false requires an empty Diagnosis")
	}
	return nil
}

// Adapter runs one ticket. Prepare sets up a workspace, Run executes, Cleanup
// tears down. ws is a per-ticket scratch directory (queue work/<slug>).
type Adapter interface {
	Prepare(ctx context.Context, t *ticket.Ticket, ws string) error
	Run(ctx context.Context, t *ticket.Ticket, ws string) (ExecResult, error)
	Cleanup(ctx context.Context, ws string) error
}

// WorkspaceProvider is an optional Adapter capability: the directory where
// this run actually works (e.g. a git worktree). The runner runs the
// acceptance gate and change detection there; default is ticket.Repo.
type WorkspaceProvider interface {
	Workdir(t *ticket.Ticket, ws string) string
}

// EnvAllowlist is the only inherited environment kept for child processes.
// Proxy variables (http_proxy/https_proxy/all_proxy) are deliberately dropped
// and NO_PROXY is set explicitly — the 烛龙 lesson: an inherited dead proxy
// silently breaks every internal call.
var EnvAllowlist = []string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "USER", "SHELL"}

// DefaultNoProxy is used when no explicit NO_PROXY is configured.
const DefaultNoProxy = "127.0.0.1,localhost,::1"

// SafeEnv builds the hardened base environment: only allowlisted variables
// are inherited (proxy variables are dropped by construction) and NO_PROXY is
// set explicitly to the configured value (or DefaultNoProxy).
func SafeEnv(noProxy string) []string {
	keep := map[string]bool{}
	for _, k := range EnvAllowlist {
		keep[k] = true
	}
	env := make([]string, 0, len(EnvAllowlist)+2)
	for _, kv := range os.Environ() {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		if keep[name] {
			env = append(env, kv)
		}
	}
	if noProxy == "" {
		noProxy = DefaultNoProxy
	}
	env = append(env, "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	return env
}

// BuildEnv constructs the child-process environment explicitly (SafeEnv plus
// the DEVAGENT_* ticket variables).
func BuildEnv(t *ticket.Ticket, ws, noProxy string) []string {
	env := SafeEnv(noProxy)
	env = append(env,
		"DEVAGENT_TICKET_SLUG="+t.Slug,
		"DEVAGENT_TICKET_TITLE="+t.Title,
		"DEVAGENT_TEST_CMD="+t.TestCmd,
		"DEVAGENT_REPO="+t.Repo,
		"DEVAGENT_WORKSPACE="+ws,
		"DEVAGENT_SCOPE="+strings.Join(t.Scope, ","),
	)
	return env
}

// ScriptAdapter runs a bash script with the ticket environment. It is the
// skeleton's default adapter: the fixture script edits the repo, runs its own
// check and commits; the runner then re-runs the acceptance gate itself.
type ScriptAdapter struct {
	Script  string
	NoProxy string
}

func (a *ScriptAdapter) Prepare(_ context.Context, _ *ticket.Ticket, ws string) error {
	if strings.TrimSpace(a.Script) == "" {
		return errors.New("executor: script adapter is missing a script")
	}
	return os.MkdirAll(ws, 0o755)
}

func (a *ScriptAdapter) Run(ctx context.Context, t *ticket.Ticket, ws string) (ExecResult, error) {
	res := ExecResult{PushStatus: PushSkippedAgentOnly}
	cmd := exec.CommandContext(ctx, "/bin/bash", a.Script)
	cmd.Dir = t.Repo
	cmd.Env = BuildEnv(t, ws, a.NoProxy)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	logPath := filepath.Join(ws, "adapter.log")
	_ = os.WriteFile(logPath, buf.Bytes(), 0o644)
	res.Evidence = logPath
	if err != nil {
		res.Done = false
		res.Gaps = append(res.Gaps, fmt.Sprintf("adapter script failed: %v", err))
		return res, nil
	}
	res.Done = true
	if sha, e := GitHead(ctx, t.Repo); e == nil {
		res.CommitSHA = sha
	}
	return res, nil
}

func (a *ScriptAdapter) Cleanup(_ context.Context, _ string) error { return nil }

// CliAdapter is a placeholder for a future adapter that drives a real coding
// agent CLI. Hardening recipe for that implementation: run the child in its
// own process group with stdin closed, CI=1 and TERM=dumb in the environment,
// an isolated workspace, explicit NO_PROXY and no inherited secrets.
type CliAdapter struct {
	Command []string
}

func (CliAdapter) Prepare(_ context.Context, _ *ticket.Ticket, _ string) error {
	return ErrNotImplemented
}

func (CliAdapter) Run(_ context.Context, _ *ticket.Ticket, _ string) (ExecResult, error) {
	return ExecResult{}, ErrNotImplemented
}

func (CliAdapter) Cleanup(_ context.Context, _ string) error { return ErrNotImplemented }

// GitHead returns the repo's HEAD SHA (empty string when the repo has no commit).
func GitHead(ctx context.Context, repo string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// ChangedSince returns the files changed relative to base (committed or still
// in the working tree, plus untracked files) and the unified diff text.
func ChangedSince(ctx context.Context, repo, base string) (files []string, diff string, err error) {
	set := map[string]bool{}
	if base != "" {
		// -z + core.quotePath=false: paths come through verbatim (no quoting or
		// octal escapes for non-ASCII / spaces).
		cmd := exec.CommandContext(ctx, "git", "-C", repo, "-c", "core.quotePath=false", "diff", "--name-only", "-z", base)
		out, e := cmd.Output()
		if e != nil {
			return nil, "", fmt.Errorf("executor: git diff --name-only: %w", e)
		}
		for _, ln := range strings.Split(string(out), "\x00") {
			if ln != "" {
				set[ln] = true
			}
		}
		dcmd := exec.CommandContext(ctx, "git", "-C", repo, "-c", "core.quotePath=false", "diff", base)
		if dout, e := dcmd.Output(); e == nil {
			diff = string(dout)
		}
	}
	stcmd := exec.CommandContext(ctx, "git", "-C", repo, "-c", "core.quotePath=false", "status", "--porcelain", "-z")
	if sout, e := stcmd.Output(); e == nil {
		parts := strings.Split(string(sout), "\x00")
		for i := 0; i < len(parts); i++ {
			entry := parts[i]
			if len(entry) < 4 {
				continue
			}
			code := entry[:2]
			path := entry[3:]
			if path != "" {
				set[path] = true
			}
			if strings.ContainsAny(code, "RC") {
				i++ // in -z mode a rename/copy is followed by the original path
			}
		}
	}
	for f := range set {
		files = append(files, f)
	}
	sort.Strings(files)
	return files, diff, nil
}

// RunTestCmd runs the ticket's test_cmd in ticket.Repo.
func RunTestCmd(ctx context.Context, t *ticket.Ticket) (int, string) {
	return RunTestCmdIn(ctx, t, t.Repo)
}

// RunTestCmdIn runs the ticket's test_cmd in dir and returns the exit code
// and combined output.
func RunTestCmdIn(ctx context.Context, t *ticket.Ticket, dir string) (int, string) {
	if strings.TrimSpace(t.TestCmd) == "" {
		return 0, ""
	}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", t.TestCmd)
	cmd.Dir = dir
	cmd.Env = BuildEnv(t, "", "")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), string(out)
	}
	return -1, string(out) + "\n" + err.Error()
}
