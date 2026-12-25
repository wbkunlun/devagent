package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/wbkunlun/devagent/internal/ticket"
)

// CliAdapter drives a real coding-agent CLI in an isolated git worktree.
//
// Every run gets a detached `git worktree` at <ws>/repo created from the
// repository's current HEAD, so the caller's checkout is never touched. The
// agent's commit stays reachable through the branch "devagent/<slug>" after
// Cleanup removes the worktree.
type CliAdapter struct {
	// Command is the agent CLI argv template. The first element is the
	// program; any argument containing "{{PROMPT}}" is replaced with the
	// rendered prompt. If no argument has the placeholder, the prompt is
	// written to the child's stdin.
	Command []string
	// NoProxy is injected as NO_PROXY for the child (see SafeEnv).
	NoProxy string
	// EnvPass lists parent env var names forwarded to the child (e.g.
	// ANTHROPIC_BASE_URL / ANTHROPIC_AUTH_TOKEN for the local gateway).
	EnvPass []string
}

// Workdir implements WorkspaceProvider: the agent works in <ws>/repo.
func (a *CliAdapter) Workdir(_ *ticket.Ticket, ws string) string { return filepath.Join(ws, "repo") }

// Prepare creates a detached git worktree at <ws>/repo from HEAD.
func (a *CliAdapter) Prepare(ctx context.Context, t *ticket.Ticket, ws string) error {
	if len(a.Command) == 0 {
		return errors.New("executor: cli adapter needs a command")
	}
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return err
	}
	wt := a.Workdir(t, ws)
	_ = os.RemoveAll(wt)
	// Crash recovery: a previous run may have died between `worktree add` and
	// Cleanup, leaving a registered-but-missing worktree that would make
	// `worktree add` fail forever ("missing but already registered"). Prune
	// clears stale registrations; live worktrees are untouched.
	prune := exec.CommandContext(ctx, "git", "-C", t.Repo, "worktree", "prune")
	if out, err := prune.CombinedOutput(); err != nil {
		return fmt.Errorf("executor: worktree prune: %v: %s", err, strings.TrimSpace(string(out)))
	}
	cmd := exec.CommandContext(ctx, "git", "-C", t.Repo, "worktree", "add", "--detach", wt, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("executor: create worktree: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return os.WriteFile(filepath.Join(ws, "worktree.repo"), []byte(t.Repo+"\n"), 0o644)
}

// Run launches the agent CLI in the worktree. The child gets its own process
// group so a context timeout kills the whole agent tree, not just the shell.
func (a *CliAdapter) Run(ctx context.Context, t *ticket.Ticket, ws string) (ExecResult, error) {
	if len(a.Command) == 0 {
		return ExecResult{}, errors.New("executor: cli adapter needs a command")
	}
	res := ExecResult{PushStatus: PushSkippedAgentOnly}
	wt := a.Workdir(t, ws)
	prompt := renderAgentPrompt(t)

	args := append([]string(nil), a.Command[1:]...)
	stdinPrompt := prompt
	for i, arg := range args {
		if strings.Contains(arg, "{{PROMPT}}") {
			args[i] = strings.ReplaceAll(arg, "{{PROMPT}}", prompt)
			stdinPrompt = ""
		}
	}

	cmd := exec.CommandContext(ctx, a.Command[0], args...)
	cmd.Dir = wt
	env := BuildEnv(t, ws, a.NoProxy)
	present := map[string]bool{}
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i >= 0 {
			present[kv[:i]] = true
		}
	}
	for _, k := range a.EnvPass {
		if present[k] {
			continue // already built in (allowlist, NO_PROXY, DEVAGENT_*); appending it would override the hardened value
		}
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	cmd.Env = env
	if stdinPrompt != "" {
		cmd.Stdin = strings.NewReader(stdinPrompt)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 10 * time.Second

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	logPath := filepath.Join(ws, "agent.log")
	_ = os.WriteFile(logPath, buf.Bytes(), 0o644)
	res.Evidence = logPath
	if err != nil {
		res.Done = false
		res.Gaps = append(res.Gaps, "cli adapter failed: "+err.Error())
		return res, nil
	}
	last := lastNonEmptyLine(buf.String())
	// Strict protocol: exactly one bare TASK_OK line counts as done — a prefix
	// match would also accept TASK_OKAY or prose starting with TASK_OK.
	// TASK_FAILED may carry ": <reason>". An exit 0 without the confirmation
	// line (truncated reply, silent death) is an unknown, not a success.
	switch {
	case strings.HasPrefix(last, "TASK_FAILED"):
		res.Done = false
		res.Gaps = append(res.Gaps, last)
		return res, nil
	case last == "TASK_OK":
		res.Done = true
	default:
		res.Done = false
		res.Gaps = append(res.Gaps, "agent did not confirm TASK_OK: "+last)
		return res, nil
	}
	if sha, e := GitHead(ctx, wt); e == nil && sha != "" {
		res.CommitSHA = sha
		if t.Slug != "" {
			_ = exec.CommandContext(ctx, "git", "-C", wt, "branch", "-f", "devagent/"+t.Slug, sha).Run()
		}
	}
	return res, nil
}

// Cleanup removes the worktree (the branch keeps the commit reachable).
func (a *CliAdapter) Cleanup(ctx context.Context, ws string) error {
	b, err := os.ReadFile(filepath.Join(ws, "worktree.repo"))
	if err != nil {
		return nil
	}
	repo := strings.TrimSpace(string(b))
	if repo == "" {
		return nil
	}
	wt := filepath.Join(ws, "repo")
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "worktree", "remove", "--force", wt)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("executor: remove worktree %s: %w: %s", wt, err, strings.TrimSpace(string(out)))
	}
	_ = os.Remove(filepath.Join(ws, "worktree.repo"))
	return nil
}

// renderAgentPrompt renders the ticket as a self-contained agent prompt.
func renderAgentPrompt(t *ticket.Ticket) string {
	var b strings.Builder
	b.WriteString("You are an autonomous coding agent working in the current git repository.\n")
	b.WriteString("Complete the ticket below. Commit your changes (do NOT push).\n")
	b.WriteString("When done, end your reply with a single line: TASK_OK or TASK_FAILED: <reason>.\n\n")
	fmt.Fprintf(&b, "Title: %s\n", t.Title)
	fmt.Fprintf(&b, "TestCmd: %s\n", t.TestCmd)
	if len(t.Scope) > 0 {
		fmt.Fprintf(&b, "Scope: %s\n", strings.Join(t.Scope, ", "))
	}
	if len(t.Acceptance) > 0 {
		b.WriteString("Acceptance:\n")
		for _, a := range t.Acceptance {
			fmt.Fprintf(&b, "- %s\n", a)
		}
	}
	if len(t.NotDo) > 0 {
		b.WriteString("Not doing:\n")
		for _, a := range t.NotDo {
			fmt.Fprintf(&b, "- %s\n", a)
		}
	}
	return b.String()
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}
