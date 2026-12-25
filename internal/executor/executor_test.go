package executor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wbkunlun/devagent/internal/ticket"
)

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

func TestValidateResultInvariant(t *testing.T) {
	if err := ValidateResult(ExecResult{Done: false, Diagnosis: "why"}); err == nil {
		t.Error("Done=false with Diagnosis must violate the invariant")
	}
	if err := ValidateResult(ExecResult{Done: false}); err != nil {
		t.Errorf("Done=false without Diagnosis is fine: %v", err)
	}
	if err := ValidateResult(ExecResult{Done: true, Diagnosis: "note"}); err != nil {
		t.Errorf("Done=true may carry a diagnosis: %v", err)
	}
}

func TestBuildEnv(t *testing.T) {
	t.Setenv("http_proxy", "http://dead-proxy.invalid:7897")
	t.Setenv("HTTPS_PROXY", "http://dead-proxy.invalid:7897")
	tk := &ticket.Ticket{Slug: "s", Title: "t", TestCmd: "true", Repo: "/repo", Scope: []string{"a", "b"}}
	env := BuildEnv(tk, "/ws", "")
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "http_proxy=") || strings.Contains(joined, "HTTPS_PROXY=") {
		t.Errorf("proxy vars must be dropped")
	}
	if !strings.Contains(joined, "NO_PROXY="+DefaultNoProxy) || !strings.Contains(joined, "no_proxy="+DefaultNoProxy) {
		t.Errorf("default NO_PROXY missing")
	}
	if !strings.Contains(joined, "DEVAGENT_TICKET_SLUG=s") || !strings.Contains(joined, "DEVAGENT_REPO=/repo") ||
		!strings.Contains(joined, "DEVAGENT_SCOPE=a,b") || !strings.Contains(joined, "DEVAGENT_WORKSPACE=/ws") ||
		!strings.Contains(joined, "DEVAGENT_TEST_CMD=true") || !strings.Contains(joined, "DEVAGENT_TICKET_TITLE=t") {
		t.Errorf("DEVAGENT_* env incomplete:\n%s", joined)
	}
	env2 := BuildEnv(tk, "/ws", "custom.local")
	if !strings.Contains(strings.Join(env2, "\n"), "NO_PROXY=custom.local") {
		t.Errorf("custom no_proxy not applied")
	}
}

func TestScriptAdapter(t *testing.T) {
	repo := newRepo(t)
	ws := t.TempDir()
	script := filepath.Join(t.TempDir(), "adapter.sh")
	// A successful adapter: modify + commit.
	body := "#!/bin/bash\nset -e\ncd \"${DEVAGENT_REPO}\"\n" +
		"printf 'the file\\n' > README.md\n" +
		"export GIT_AUTHOR_DATE='2026-12-24T12:00:00+08:00' GIT_COMMITTER_DATE='2026-12-24T12:00:00+08:00'\n" +
		"git add README.md\n" +
		"git -c user.name=devagent -c user.email=devagent@example.invalid commit -q -m 'fix: typo'\n"
	_ = os.WriteFile(script, []byte(body), 0o755)
	tk := &ticket.Ticket{Slug: "s", Repo: repo, TestCmd: "true"}
	a := &ScriptAdapter{Script: script}
	if err := a.Prepare(context.Background(), tk, ws); err != nil {
		t.Fatal(err)
	}
	rs, err := a.Run(context.Background(), tk, ws)
	if err != nil {
		t.Fatal(err)
	}
	if !rs.Done || rs.CommitSHA == "" || rs.PushStatus != PushSkippedAgentOnly {
		t.Errorf("unexpected result: %+v", rs)
	}
	if b, err := os.ReadFile(rs.Evidence); err != nil || len(b) != 0 {
		// log exists even if empty
		if err != nil {
			t.Errorf("evidence log missing: %v", err)
		}
	}
	if err := a.Cleanup(context.Background(), ws); err != nil {
		t.Error(err)
	}

	// A failing adapter: Done=false, Diagnosis empty, Gaps non-empty.
	bad := filepath.Join(t.TempDir(), "bad.sh")
	_ = os.WriteFile(bad, []byte("#!/bin/bash\necho boom >&2\nexit 3\n"), 0o755)
	rs2, err := (&ScriptAdapter{Script: bad}).Run(context.Background(), tk, ws)
	if err != nil {
		t.Fatal(err)
	}
	if rs2.Done || rs2.Diagnosis != "" || len(rs2.Gaps) == 0 {
		t.Errorf("failed adapter result wrong: %+v", rs2)
	}
	if err := ValidateResult(rs2); err != nil {
		t.Errorf("failed adapter must still satisfy invariant: %v", err)
	}
	// Empty script config errors at Prepare.
	if err := (&ScriptAdapter{}).Prepare(context.Background(), tk, ws); err == nil {
		t.Error("empty script must error")
	}
}

func TestGitHelpers(t *testing.T) {
	repo := newRepo(t)
	base, err := GitHead(context.Background(), repo)
	if err != nil || base == "" {
		t.Fatalf("GitHead: %q %v", base, err)
	}
	if _, err := GitHead(context.Background(), t.TempDir()); err == nil {
		t.Errorf("GitHead on non-repo must error")
	}
	_ = os.WriteFile(filepath.Join(repo, "README.md"), []byte("changed\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "extra.txt"), []byte("new\n"), 0o644)
	files, diff, err := ChangedSince(context.Background(), repo, base)
	if err != nil {
		t.Fatal(err)
	}
	has := map[string]bool{}
	for _, f := range files {
		has[f] = true
	}
	if !has["README.md"] || !has["extra.txt"] {
		t.Errorf("changed files = %v", files)
	}
	if !strings.Contains(diff, "changed") {
		t.Errorf("diff missing change: %q", diff)
	}
	// base="" still picks up modified + untracked via status.
	files2, _, err := ChangedSince(context.Background(), repo, "")
	if err != nil || len(files2) == 0 {
		t.Errorf("empty-base ChangedSince: %v %v", files2, err)
	}
	// Rename handling in status.
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "c2")
	gitRun(t, repo, "mv", "extra.txt", "moved.txt")
	files3, _, err := ChangedSince(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	foundMoved := false
	for _, f := range files3 {
		if f == "moved.txt" {
			foundMoved = true
		}
	}
	if !foundMoved {
		t.Errorf("renamed file not reported: %v", files3)
	}
}

func TestRunTestCmd(t *testing.T) {
	repo := newRepo(t)
	tk := &ticket.Ticket{Repo: repo, TestCmd: "grep -q teh README.md"}
	if rc, _ := RunTestCmd(context.Background(), tk); rc != 0 {
		t.Errorf("expected rc=0, got %d", rc)
	}
	tk.TestCmd = "exit 7"
	if rc, _ := RunTestCmd(context.Background(), tk); rc != 7 {
		t.Errorf("expected rc=7, got %d", rc)
	}
	tk.TestCmd = ""
	if rc, _ := RunTestCmd(context.Background(), tk); rc != 0 {
		t.Errorf("empty test_cmd rc=%d", rc)
	}
	tk.TestCmd = "definitely-not-a-command-xyz"
	if rc, _ := RunTestCmd(context.Background(), tk); rc == 0 {
		t.Errorf("bad command should not pass")
	}
}

func TestChangedSinceChinesePath(t *testing.T) {
	repo := newRepo(t)
	base, err := GitHead(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	name := "中文 说明.md"
	if err := os.WriteFile(filepath.Join(repo, name), []byte("内容\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, _, err := ChangedSince(context.Background(), repo, base)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files {
		if f == name {
			found = true
		}
	}
	if !found {
		t.Errorf("non-ASCII path not reported verbatim: %v", files)
	}
}

func TestSafeEnv(t *testing.T) {
	t.Setenv("all_proxy", "socks5://dead.invalid:1")
	env := SafeEnv("")
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "all_proxy=") {
		t.Errorf("all_proxy must be dropped")
	}
	if !strings.Contains(joined, "NO_PROXY="+DefaultNoProxy) {
		t.Errorf("default NO_PROXY missing")
	}
	if !strings.Contains(strings.Join(SafeEnv("x.local"), "\n"), "NO_PROXY=x.local") {
		t.Errorf("custom NO_PROXY missing")
	}
}

func TestRunTestCmdInUsesGivenDir(t *testing.T) {
	repo := newRepo(t) // 仓库里没有 marker.txt
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "marker.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	tk := &ticket.Ticket{Repo: repo, TestCmd: "test -f marker.txt"}
	if rc, _ := RunTestCmdIn(context.Background(), tk, other); rc != 0 {
		t.Errorf("gate must run in the given dir: rc=%d", rc)
	}
	if rc, _ := RunTestCmdIn(context.Background(), tk, repo); rc == 0 {
		t.Errorf("gate must fail in the repo dir (no marker)")
	}
}

func writeFakeAgent(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fake-agent.sh")
	if err := os.WriteFile(p, []byte("#!/bin/bash\nset -euo pipefail\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

const fakeAgentBody = `cat >/dev/null   # consume stdin prompt
printf 'the file\n' > README.md
export GIT_AUTHOR_DATE='2026-12-24T12:00:00+08:00' GIT_COMMITTER_DATE='2026-12-24T12:00:00+08:00'
git add README.md
git -c user.name=devagent -c user.email=devagent@example.invalid commit -q -m 'fix: typo'
echo TASK_OK
`

func TestCliAdapterWorktreeRun(t *testing.T) {
	repo := newRepo(t)
	ws := t.TempDir()
	tk := &ticket.Ticket{Slug: "simple-fix", Title: "修复拼写", Repo: repo, TestCmd: "grep -q 'the file' README.md", Scope: []string{"README.md"}, Acceptance: []string{"README.md 已修"}, NotDo: []string{"不改 A", "不改 B"}}
	a := &CliAdapter{Command: []string{"/bin/bash", writeFakeAgent(t, fakeAgentBody)}}
	if err := a.Prepare(context.Background(), tk, ws); err != nil {
		t.Fatal(err)
	}
	wt := a.Workdir(tk, ws)
	if _, err := os.Stat(filepath.Join(wt, "README.md")); err != nil {
		t.Fatalf("worktree not created: %v", err)
	}
	rs, err := a.Run(context.Background(), tk, ws)
	if err != nil {
		t.Fatal(err)
	}
	if !rs.Done || rs.CommitSHA == "" || rs.PushStatus != PushSkippedAgentOnly {
		t.Fatalf("result = %+v", rs)
	}
	logb, err := os.ReadFile(rs.Evidence)
	if err != nil || !strings.Contains(string(logb), "TASK_OK") {
		t.Errorf("agent log missing TASK_OK: %v %q", err, logb)
	}
	// main checkout untouched; branch keeps the commit after cleanup
	if b, _ := os.ReadFile(filepath.Join(repo, "README.md")); !strings.Contains(string(b), "teh file") {
		t.Errorf("main checkout must stay untouched: %q", b)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("worktree dir missing before cleanup")
	}
	if err := a.Cleanup(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); err == nil {
		t.Errorf("worktree dir must be removed by cleanup")
	}
	sha := gitRun(t, repo, "rev-parse", "devagent/simple-fix")
	if sha != rs.CommitSHA {
		t.Errorf("branch devagent/simple-fix = %s, want %s", sha, rs.CommitSHA)
	}
}

func TestCliAdapterFailureModes(t *testing.T) {
	repo := newRepo(t)
	ws := t.TempDir()
	tk := &ticket.Ticket{Slug: "x", Repo: repo}
	// exit 3
	bad := &CliAdapter{Command: []string{"/bin/bash", writeFakeAgent(t, "exit 3\n")}}
	if err := bad.Prepare(context.Background(), tk, ws); err != nil {
		t.Fatal(err)
	}
	rs, err := bad.Run(context.Background(), tk, ws)
	if err != nil {
		t.Fatal(err)
	}
	if rs.Done || rs.Diagnosis != "" || len(rs.Gaps) == 0 {
		t.Errorf("failed cli run = %+v", rs)
	}
	_ = bad.Cleanup(context.Background(), ws)
	// TASK_FAILED line
	ws2 := t.TempDir()
	tf := &CliAdapter{Command: []string{"/bin/bash", writeFakeAgent(t, "echo 'TASK_FAILED: broken'\n")}}
	if err := tf.Prepare(context.Background(), tk, ws2); err != nil {
		t.Fatal(err)
	}
	rs2, _ := tf.Run(context.Background(), tk, ws2)
	if rs2.Done || len(rs2.Gaps) == 0 {
		t.Errorf("TASK_FAILED should mark Done=false: %+v", rs2)
	}
	_ = tf.Cleanup(context.Background(), ws2)
	// exit 0 WITHOUT TASK_OK: strict protocol must not mark Done.
	ws4 := t.TempDir()
	silent := &CliAdapter{Command: []string{"/bin/bash", writeFakeAgent(t, "echo 'all done'\n")}}
	if err := silent.Prepare(context.Background(), tk, ws4); err != nil {
		t.Fatal(err)
	}
	rs4, _ := silent.Run(context.Background(), tk, ws4)
	if rs4.Done || rs4.Diagnosis != "" || len(rs4.Gaps) == 0 || !strings.Contains(rs4.Gaps[0], "TASK_OK") {
		t.Errorf("missing TASK_OK must mark Done=false with a gap: %+v", rs4)
	}
	_ = silent.Cleanup(context.Background(), ws4)
	// TASK_OKAY is not TASK_OK: the confirmation must be an exact match.
	ws5 := t.TempDir()
	prefix := &CliAdapter{Command: []string{"/bin/bash", writeFakeAgent(t, "echo 'TASK_OKAY mostly'\n")}}
	if err := prefix.Prepare(context.Background(), tk, ws5); err != nil {
		t.Fatal(err)
	}
	rs5, _ := prefix.Run(context.Background(), tk, ws5)
	if rs5.Done || len(rs5.Gaps) == 0 {
		t.Errorf("TASK_OKAY must not count as TASK_OK: %+v", rs5)
	}
	_ = prefix.Cleanup(context.Background(), ws5)
	// timeout must kill the process group and return quickly
	ws3 := t.TempDir()
	slow := &CliAdapter{Command: []string{"/bin/bash", writeFakeAgent(t, "sleep 30\n")}}
	if err := slow.Prepare(context.Background(), tk, ws3); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	var rs3 ExecResult
	done := make(chan struct{})
	go func() {
		rs3, _ = slow.Run(ctx, tk, ws3)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Errorf("timeout did not kill quickly")
	}
	if rs3.Done {
		t.Errorf("timed out run must not be Done")
	}
	_ = slow.Cleanup(context.Background(), ws3)
}

func TestCliAdapterStaleWorktreeRecovery(t *testing.T) {
	repo := newRepo(t)
	ws := t.TempDir()
	tk := &ticket.Ticket{Slug: "stale-recover", Repo: repo}
	first := &CliAdapter{Command: []string{"/bin/bash", writeFakeAgent(t, "exit 0\n")}}
	if err := first.Prepare(context.Background(), tk, ws); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash: the registered worktree dir disappears, Cleanup never ran.
	if err := os.RemoveAll(filepath.Join(ws, "repo")); err != nil {
		t.Fatal(err)
	}
	second := &CliAdapter{Command: []string{"/bin/bash", writeFakeAgent(t, "exit 0\n")}}
	if err := second.Prepare(context.Background(), tk, ws); err != nil {
		t.Fatalf("Prepare must recover from a stale worktree registration: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "repo", ".git")); err != nil {
		t.Fatalf("worktree not recreated: %v", err)
	}
	if err := second.Cleanup(context.Background(), ws); err != nil {
		t.Fatalf("cleanup after recovery: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "repo")); err == nil {
		t.Errorf("worktree must be removed by cleanup")
	}
}

func TestCliAdapterEnvPassDedup(t *testing.T) {
	repo := newRepo(t)
	ws := t.TempDir()
	// Go's os/exec dedups a duplicate Env last-wins, so a naive EnvPass entry
	// for an already-built variable (allowlist PATH, NO_PROXY, DEVAGENT_*)
	// would silently REPLACE the hardened value with the raw parent value.
	// Skipped EnvPass names must leave the built env intact: the child must
	// still see the configured NO_PROXY, not the parent's. /usr/bin/env dumps
	// its raw environ to stdout, which the adapter captures in the agent log.
	t.Setenv("NO_PROXY", "dedup-probe.invalid")
	a := &CliAdapter{Command: []string{"/usr/bin/env"}, EnvPass: []string{"PATH", "NO_PROXY"}}
	tk := &ticket.Ticket{Slug: "dedup", Repo: repo}
	if err := a.Prepare(context.Background(), tk, ws); err != nil {
		t.Fatal(err)
	}
	rs, err := a.Run(context.Background(), tk, ws)
	if err != nil {
		t.Fatal(err)
	}
	logb, rerr := os.ReadFile(rs.Evidence)
	if rerr != nil {
		t.Fatal(rerr)
	}
	want := "NO_PROXY=" + DefaultNoProxy
	found := false
	for _, ln := range strings.Split(string(logb), "\n") {
		if strings.HasPrefix(ln, "NO_PROXY=") {
			found = true
			if ln != want {
				t.Errorf("child NO_PROXY = %q, want %q (EnvPass must not override the built env)", ln, want)
			}
		}
	}
	if !found {
		t.Errorf("NO_PROXY missing from the child env")
	}
	if !strings.Contains(string(logb), "PATH=") {
		t.Errorf("PATH missing from the child env")
	}
	_ = a.Cleanup(context.Background(), ws)
}

func TestCliAdapterEnvPassAndPromptSubstitution(t *testing.T) {
	repo := newRepo(t)
	ws := t.TempDir()
	t.Setenv("DEMO_GATEWAY_TOKEN", "tok-123")
	script := writeFakeAgent(t, "printf '%s' \"${DEMO_GATEWAY_TOKEN:-missing}\" > passed.txt\nprintf '%s' \"$1\" > prompt_arg.txt\ncat > stdin.txt\n")
	a := &CliAdapter{Command: []string{"/bin/bash", script, "{{PROMPT}}"}, EnvPass: []string{"DEMO_GATEWAY_TOKEN"}}
	tk := &ticket.Ticket{Slug: "env", Repo: repo, Title: "修复拼写", TestCmd: "true", Scope: []string{"README.md"}, Acceptance: []string{"a"}, NotDo: []string{"b", "c"}}
	if err := a.Prepare(context.Background(), tk, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(context.Background(), tk, ws); err != nil {
		t.Fatal(err)
	}
	wt := a.Workdir(tk, ws)
	if b, _ := os.ReadFile(filepath.Join(wt, "passed.txt")); string(b) != "tok-123" {
		t.Errorf("EnvPass did not forward var: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, "prompt_arg.txt")); !strings.Contains(string(b), "修复拼写") {
		t.Errorf("{{PROMPT}} substitution missing: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, "stdin.txt")); len(b) != 0 {
		t.Errorf("prompt must not also go to stdin when {{PROMPT}} was substituted")
	}
	// default mode: prompt on stdin
	ws2 := t.TempDir()
	script2 := writeFakeAgent(t, "cat > prompt_stdin.txt\n")
	a2 := &CliAdapter{Command: []string{"/bin/bash", script2}}
	if err := a2.Prepare(context.Background(), tk, ws2); err != nil {
		t.Fatal(err)
	}
	if _, err := a2.Run(context.Background(), tk, ws2); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(a2.Workdir(tk, ws2), "prompt_stdin.txt")); !strings.Contains(string(b), "修复拼写") {
		t.Errorf("stdin prompt missing: %q", b)
	}
}
