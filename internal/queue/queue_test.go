package queue

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wbkunlun/devagent/internal/executor"
	"github.com/wbkunlun/devagent/internal/state"
)

func mkGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// validTicket builds a lint-clean ticket.
func validTicket(repo, title, created string, prio int) string {
	p := ""
	if prio > 0 {
		p = string(rune('0' + prio))
	} else {
		p = "1"
	}
	return "---\n" +
		"title: " + title + "\n" +
		"repo: " + repo + "\n" +
		"test_cmd: test -f README.md\n" +
		"scope: README.md\n" +
		"priority: " + p + "\n" +
		"team: off\n" +
		"scale: S\n" +
		"created: " + created + "\n" +
		"---\n" +
		"\n## 需求描述\n修复。\n\n## 验收标准\n- [ ] README.md 存在\n\n### 不做\n- 不改 A\n- 不改 B\n"
}

func setupQueue(t *testing.T, now time.Time) (*Queue, *state.Audit) {
	t.Helper()
	audit, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q, err := Open(t.TempDir(), func() time.Time { return now }, audit)
	if err != nil {
		t.Fatal(err)
	}
	return q, audit
}

func writePending(t *testing.T, q *Queue, name, content string) string {
	t.Helper()
	p := filepath.Join(q.Root, "pending", name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOpenErrors(t *testing.T) {
	if _, err := Open("", func() time.Time { return time.Time{} }, nil); err == nil {
		t.Error("empty root must error")
	}
	if _, err := Open(t.TempDir(), nil, nil); err == nil {
		t.Error("nil clock must error")
	}
	q, err := Open(t.TempDir(), func() time.Time { return time.Time{} }, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range stateDirs {
		if _, err := os.Stat(filepath.Join(q.Root, d)); err != nil {
			t.Errorf("dir %s missing", d)
		}
	}
	if q.WorkDir("x") == "" || q.ReportsDir() == "" {
		t.Error("empty dir helpers")
	}
}

func TestLoadSortsAndParks(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	q, audit := setupQueue(t, now)
	repo := mkGitRepo(t)
	writePending(t, q, "2026-12-24-b-ticket.md", validTicket(repo, "修复乙", "2026-12-24", 2))
	writePending(t, q, "2026-12-24-a-ticket.md", validTicket(repo, "修复甲", "2026-12-24", 1))
	writePending(t, q, "2026-12-24-c-ticket.md", validTicket(repo, "修复丙", "2026-12-23", 1))
	// bad lint (no acceptance checkbox) → auto parked
	bad := validTicket(repo, "坏单", "2026-12-24", 1)
	badFile := filepath.Join(q.Root, "pending", "2026-12-24-bad.md")
	_ = os.WriteFile(badFile, []byte(bad), 0o644)
	badBody := validTicket(repo, "坏单", "2026-12-24", 1)
	badBody = replaceFirst(badBody, "- [ ] README.md 存在\n", "无勾选项\n")
	_ = os.WriteFile(badFile, []byte(badBody), 0o644)
	// unparseable → parked
	_ = os.WriteFile(filepath.Join(q.Root, "pending", "garbage.md"), []byte("not a ticket"), 0o644)

	cnt, err := q.CountPending()
	if err != nil || cnt != 5 {
		t.Fatalf("CountPending=%d err=%v", cnt, err)
	}
	got, err := q.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("Load returned %d tickets, want 3", len(got))
	}
	if got[0].Slug != "c-ticket" || got[1].Slug != "a-ticket" || got[2].Slug != "b-ticket" {
		t.Errorf("order = %s, %s, %s", got[0].Slug, got[1].Slug, got[2].Slug)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "paused", "2026-12-24-bad.md")); err != nil {
		t.Errorf("bad ticket not parked: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(q.Root, "paused", "2026-12-24-bad.md.reason")); err != nil || len(b) == 0 {
		t.Errorf("bad ticket reason missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "paused", "garbage.md")); err != nil {
		t.Errorf("garbage not parked: %v", err)
	}
	recs, _ := audit.Records()
	badEvents := 0
	for _, r := range recs {
		if r.Event == "bad_ticket_parked" {
			badEvents++
		}
	}
	if badEvents != 2 {
		t.Errorf("bad_ticket_parked events = %d, want 2", badEvents)
	}
}

func replaceFirst(s, old, new string) string {
	for i := 0; i+len(old) <= len(s); i++ {
		if s[i:i+len(old)] == old {
			return s[:i] + new + s[i+len(old):]
		}
	}
	return s
}

func TestFreshnessSkip(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	q, _ := setupQueue(t, now)
	if q.FreshnessSkip(time.Minute) {
		t.Error("empty queue must not skip")
	}
	if q.FreshnessSkip(0) {
		t.Error("zero duration must not skip")
	}
	repo := mkGitRepo(t)
	p := writePending(t, q, "2026-12-24-a.md", validTicket(repo, "修复", "2026-12-24", 1))
	fresh := now.Add(-10 * time.Second)
	if err := os.Chtimes(p, fresh, fresh); err != nil {
		t.Fatal(err)
	}
	if !q.FreshnessSkip(time.Minute) {
		t.Errorf("recent file should trigger freshness skip")
	}
	old := now.Add(-2 * time.Hour)
	_ = os.Chtimes(p, old, old)
	if q.FreshnessSkip(time.Minute) {
		t.Errorf("old file should not trigger freshness skip")
	}
	_ = os.Remove(p)
	if q.FreshnessSkip(time.Minute) {
		t.Errorf("empty dir must not skip")
	}
	// A directory without pending dir returns false too.
	q2 := &Queue{Root: filepath.Join(t.TempDir(), "missing")}
	if q2.FreshnessSkip(time.Minute) {
		t.Errorf("missing pending dir must not skip")
	}
}

func TestTransitions(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	q, audit := setupQueue(t, now)
	repo := mkGitRepo(t)
	for _, name := range []string{"done", "failed", "changed", "paused"} {
		writePending(t, q, "2026-12-24-"+name+".md", validTicket(repo, "修复"+name, "2026-12-24", 1))
	}
	tks, err := q.Load()
	if err != nil || len(tks) != 4 {
		t.Fatalf("load: %d %v", len(tks), err)
	}
	bySlug := map[string]int{}
	for i, tk := range tks {
		bySlug[tk.Slug] = i
	}
	rs := executor.ExecResult{Done: true, CommitSHA: "abc", PushStatus: executor.PushSkippedAgentOnly, VerifyRuns: 1}
	// Claim + Done for "done".
	td := tks[bySlug["done"]]
	if err := q.Claim(td); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "work", "2026-12-24-done.md")); err != nil {
		t.Error("claim did not move to work/")
	}
	if err := q.Done(td, rs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "done", "2026-12-24-done.md")); err != nil {
		t.Error("Done did not move to done/")
	}
	// Illegal: Done again (not in work/) must fail.
	if err := q.Done(td, rs); err == nil {
		t.Error("illegal transition must fail")
	}
	// Failed.
	tf := tks[bySlug["failed"]]
	_ = q.Claim(tf)
	if err := q.Fail(tf, executor.ExecResult{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "failed", "2026-12-24-failed.md")); err != nil {
		t.Error("Fail did not move to failed/")
	}
	// Changed with reason.
	tc := tks[bySlug["changed"]]
	_ = q.Claim(tc)
	if err := q.Changed(tc, rs, "review request_changes"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "changed", "2026-12-24-changed.md")); err != nil {
		t.Error("Changed did not move to changed/")
	}
	// Park writes reason file.
	tp := tks[bySlug["paused"]]
	_ = q.Claim(tp)
	if err := q.Park(tp, "needs clarification"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(q.Root, "paused", "2026-12-24-paused.md.reason")); err != nil || string(b) != "needs clarification\n" {
		t.Errorf("park reason = %q err=%v", string(b), err)
	}
	// Claim on a ticket already moved out → error.
	if err := q.Claim(td); err == nil {
		t.Error("claiming an archived ticket must fail")
	}
	if err := q.Claim(nil); err == nil {
		t.Error("nil ticket must fail")
	}
	// Audit recorded claim + archive events.
	recs, _ := audit.Records()
	if err := audit.Verify(); err != nil {
		t.Fatalf("audit chain broke: %v", err)
	}
	claims, archives := 0, 0
	for _, r := range recs {
		switch r.Event {
		case "claim":
			claims++
		case "archive":
			archives++
		}
	}
	if claims != 4 || archives != 4 {
		t.Errorf("claims=%d archives=%d", claims, archives)
	}
}

func TestLock(t *testing.T) {
	dir := t.TempDir()
	release, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir); !errors.Is(err, ErrLocked) {
		t.Errorf("second lock err = %v, want ErrLocked", err)
	}
	release()
	release() // idempotent
	release2, err := Lock(dir)
	if err != nil {
		t.Fatalf("relock failed: %v", err)
	}
	release2()
	// Passing a regular file as the lock dir fails.
	f := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(f, []byte("x"), 0o644)
	if _, err := Lock(f); err == nil {
		t.Error("lock on a file path must fail")
	}
}

func TestRecoverWork(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	q, audit := setupQueue(t, now)
	repo := mkGitRepo(t)
	left := validTicket(repo, "残留样本", "2026-12-24", 1)
	if err := os.WriteFile(filepath.Join(q.Root, "work", "2026-12-24-left.md"), []byte(left), 0o644); err != nil {
		t.Fatal(err)
	}
	// Workspace dirs and non-md files are left alone.
	if err := os.MkdirAll(filepath.Join(q.Root, "work", "some-slug"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(q.Root, "work", "adapter.log"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := q.RecoverWork()
	if err != nil || n != 1 {
		t.Fatalf("RecoverWork = %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "pending", "2026-12-24-left.md")); err != nil {
		t.Errorf("leftover not moved back to pending: %v", err)
	}
	recs, _ := audit.Records()
	found := false
	for _, r := range recs {
		if r.Event == "work_recovered" {
			found = true
		}
	}
	if !found {
		t.Errorf("work_recovered audit event missing")
	}
	// The recovered ticket is now visible to Load.
	tks, err := q.Load()
	if err != nil || len(tks) != 1 || tks[0].Slug != "left" {
		t.Errorf("Load after recover: %d %v", len(tks), err)
	}
	// Second recovery is a no-op.
	if n2, err := q.RecoverWork(); err != nil || n2 != 0 {
		t.Errorf("second RecoverWork = %d, %v", n2, err)
	}
}

func TestFreshnessSkipFutureMtime(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	q, _ := setupQueue(t, now)
	repo := mkGitRepo(t)
	p := writePending(t, q, "2026-12-24-a.md", validTicket(repo, "修复", "2026-12-24", 1))
	future := now.Add(time.Hour)
	_ = os.Chtimes(p, future, future)
	if q.FreshnessSkip(time.Minute) {
		t.Errorf("future mtime relative to the injected clock must not count as fresh")
	}
}

func TestRequeueFailedAndArchiveFailed(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	q, audit := setupQueue(t, now)
	repo := mkGitRepo(t)
	for _, n := range []string{"2026-12-24-t1.md", "2026-12-24-t2.md"} {
		if err := os.WriteFile(filepath.Join(q.Root, "failed", n), []byte(validTicket(repo, "修复"+n[:4], "2026-12-24", 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.RequeueFailed("t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "pending", "2026-12-24-t1.md")); err != nil {
		t.Errorf("requeue did not move to pending: %v", err)
	}
	if err := q.ArchiveFailed("t2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "failed-archive", "2026-12-24", "2026-12-24-t2.md")); err != nil {
		t.Errorf("archive did not move to failed-archive/<day>/: %v", err)
	}
	if err := q.RequeueFailed("nope"); err == nil {
		t.Error("missing slug must error")
	}
	recs, _ := audit.Records()
	seens := map[string]bool{}
	for _, r := range recs {
		seens[r.Event] = true
	}
	if !seens["triage_requeue"] || !seens["triage_archive"] {
		t.Errorf("audit events missing: %v", seens)
	}
}
