package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wbkunlun/devagent/internal/retro"
)

// testNow is the --now value every cmd test injects (no real clock involved).
const testNow = "2026-12-24T12:00:00Z"

// fixedNow is the injected ledger clock. retro.Ledger keeps its clock
// unexported, so the same closure is handed to every retro.Open.
func fixedNow() time.Time { return time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC) }

func testLedger(t *testing.T) (string, *retro.Ledger) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "retro.json")
	l, err := retro.Open(path, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	return path, l
}

func TestCmdRetroUsageErrors(t *testing.T) {
	// no subcommand → rc 2 (rejected before any config/ledger is touched)
	if rc := cmdRetro(nil); rc != 2 {
		t.Errorf("no subcommand rc = %d, want 2", rc)
	}
	// The remaining cases reach the ledger, so --ledger points at a temp file
	// instead of the default <state_dir>/retro.json.
	path := filepath.Join(t.TempDir(), "retro.json")
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"unknown subcommand", []string{"--ledger", path, "frobnicate"}},
		{"accept without id", []string{"--ledger", path, "accept"}},
		{"reject without id", []string{"--ledger", path, "reject"}},
	} {
		if rc := cmdRetro(tc.args); rc != 2 {
			t.Errorf("%s rc = %d, want 2", tc.name, rc)
		}
	}
}

func TestCmdRetroListAndAccept(t *testing.T) {
	path, l := testLedger(t)
	it, err := l.Record(retro.Finding{Kind: "review", Issue: "outside scope: a.txt", Loc: "a.txt:1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	// list shows the open item
	if rc := cmdRetro([]string{"--ledger", path, "--now", testNow, "list"}); rc != 0 {
		t.Errorf("list rc = %d, want 0", rc)
	}
	// accept persists
	if rc := cmdRetro([]string{"--ledger", path, "--now", testNow, "accept", it.ID}); rc != 0 {
		t.Errorf("accept rc = %d, want 0", rc)
	}
	l2, err := retro.Open(path, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := l2.Get(it.ID)
	if !ok {
		t.Fatalf("item %s missing after accept", it.ID)
	}
	if got.Status != retro.StatusAccepted {
		t.Errorf("after accept status = %q, want %q", got.Status, retro.StatusAccepted)
	}
}

func TestCmdRetroRejectRequiresEvidence(t *testing.T) {
	path, l := testLedger(t)
	it, err := l.Record(retro.Finding{Kind: "review", Issue: "outside scope: b.txt", Loc: "b.txt:2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	// no --reason → usage error
	if rc := cmdRetro([]string{"--ledger", path, "reject", it.ID}); rc != 2 {
		t.Errorf("reject without reason rc = %d, want 2", rc)
	}
	// a reason without file:line evidence is refused by the ledger
	if rc := cmdRetro([]string{"--ledger", path, "reject", it.ID, "--reason", "not a real problem"}); rc != 1 {
		t.Errorf("reject without evidence rc = %d, want 1", rc)
	}
	// an evidence-carrying reason persists
	if rc := cmdRetro([]string{"--ledger", path, "reject", it.ID, "--reason", "false positive: b.txt:2"}); rc != 0 {
		t.Errorf("reject rc = %d, want 0", rc)
	}
	l2, err := retro.Open(path, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := l2.Get(it.ID)
	if !ok {
		t.Fatalf("item %s missing after reject", it.ID)
	}
	if got.Status != retro.StatusRejected {
		t.Errorf("after reject status = %q, want %q", got.Status, retro.StatusRejected)
	}
}

func TestCmdRetroBatchWritesPendingTicket(t *testing.T) {
	path, l := testLedger(t)
	it, err := l.Record(retro.Finding{Kind: "review", Issue: "outside scope: a.txt", Loc: "a.txt:1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Accept(it.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	qroot := filepath.Join(t.TempDir(), "queue")
	rc := cmdRetro([]string{"--ledger", path, "--now", testNow, "batch",
		"--queue-root", qroot, "--repo", repo, "--test-cmd", "true", "--scope", "README.md"})
	if rc != 0 {
		t.Fatalf("batch rc = %d, want 0", rc)
	}
	if _, err := os.Stat(filepath.Join(qroot, "pending", "2026-12-24-imp-batch.md")); err != nil {
		t.Errorf("batch pending ticket missing: %v", err)
	}
}
