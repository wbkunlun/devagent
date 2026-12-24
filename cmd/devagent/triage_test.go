package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCmdTriageApplyMovesFailedToPending(t *testing.T) {
	now := "2026-12-24T12:00:00Z"
	stateDir := t.TempDir()
	auditDir := t.TempDir()
	qroot := t.TempDir()
	// pending dir is created by queue.Open during cmdTriage; seed a failed ticket
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	failedDir := filepath.Join(qroot, "failed")
	if err := os.MkdirAll(failedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tkText := "---\ntitle: 失败样本\nrepo: " + repo + "\ntest_cmd: true\nscope: README.md\npriority: 1\nteam: off\nscale: S\ncreated: 2026-12-24\n---\n\n## 需求描述\n修复。\n\n## 验收标准\n- [ ] 通过\n\n### 不做\n- 不改 A\n- 不改 B\n"
	name := "2026-12-24-slug-1.md"
	if err := os.WriteFile(filepath.Join(failedDir, name), []byte(tkText), 0o644); err != nil {
		t.Fatal(err)
	}
	findings := filepath.Join(t.TempDir(), "findings.json")
	if err := os.WriteFile(findings, []byte(`[{"kind":"timeout","id":"slug-1"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	rc := cmdTriage([]string{"--apply", "--state-dir", stateDir, "--audit-dir", auditDir, "--queue-root", qroot, "--findings", findings, "--now", now})
	if rc != 0 {
		t.Fatalf("triage --apply rc = %d, want 0", rc)
	}
	if _, err := os.Stat(filepath.Join(qroot, "pending", name)); err != nil {
		t.Errorf("requeued ticket not in pending: %v", err)
	}
	if _, err := os.Stat(filepath.Join(failedDir, name)); !os.IsNotExist(err) {
		t.Errorf("requeued ticket still in failed (err = %v)", err)
	}
}
