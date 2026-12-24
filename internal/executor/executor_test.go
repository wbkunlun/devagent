package executor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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

func TestCliAdapterPlaceholder(t *testing.T) {
	a := CliAdapter{Command: []string{"true"}}
	if err := a.Prepare(context.Background(), &ticket.Ticket{}, ""); err != ErrNotImplemented {
		t.Errorf("prepare err = %v", err)
	}
	if _, err := a.Run(context.Background(), &ticket.Ticket{}, ""); err != ErrNotImplemented {
		t.Errorf("run err = %v", err)
	}
	if err := a.Cleanup(context.Background(), ""); err != ErrNotImplemented {
		t.Errorf("cleanup err = %v", err)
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
