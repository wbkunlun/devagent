package retro

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wbkunlun/devagent/internal/ticket"
)

func openLedger(t *testing.T) (*Ledger, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "retro.json")
	l, err := Open(p, func() time.Time { return time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	return l, p
}

func TestOpenErrors(t *testing.T) {
	if _, err := Open("", func() time.Time { return time.Time{} }); err == nil {
		t.Error("empty path must error")
	}
	if _, err := Open("x.json", nil); err == nil {
		t.Error("nil clock must error")
	}
	dir := t.TempDir()
	bad := filepath.Join(dir, "retro.json")
	_ = os.WriteFile(bad, []byte("{bad"), 0o600)
	if _, err := Open(bad, func() time.Time { return time.Time{} }); err == nil {
		t.Error("corrupt ledger must error")
	}
	blank := filepath.Join(dir, "blank.json")
	_ = os.WriteFile(blank, []byte("\n"), 0o600)
	if _, err := Open(blank, func() time.Time { return time.Time{} }); err != nil {
		t.Errorf("blank ledger should open: %v", err)
	}
}

func TestRecordAndRecurrences(t *testing.T) {
	l, _ := openLedger(t)
	f := Finding{Kind: "review", Issue: "changed file outside scope whitelist: other.txt", Loc: "other.txt:1", Severity: "blocking"}
	it, err := l.Record(f)
	if err != nil {
		t.Fatal(err)
	}
	if it.ID != "IMP-0001" || it.Status != StatusOpen || it.Recurrences != 1 || it.GateCandidate {
		t.Errorf("first record = %+v", it)
	}
	if n := len(l.GateCandidates()); n != 0 {
		t.Errorf("no gate candidates after 1 record, got %d", n)
	}
	// Second occurrence of the same class → recurrences=2 + gate candidate.
	it2, err := l.Record(f)
	if err != nil {
		t.Fatal(err)
	}
	if it2.Recurrences != 2 || !it2.GateCandidate {
		t.Errorf("second record = %+v", it2)
	}
	cands := l.GateCandidates()
	if len(cands) != 1 || cands[0].Kind != KindGateCandidate || !strings.HasPrefix(cands[0].Title, "门禁候选: ") {
		t.Errorf("gate candidates = %+v", cands)
	}
	if !strings.Contains(cands[0].Reason, "IMP-0001") {
		t.Errorf("gate candidate reason = %q", cands[0].Reason)
	}
	// Third occurrence: still only one gate candidate.
	it3, _ := l.Record(f)
	if it3.Recurrences != 3 || len(l.GateCandidates()) != 1 {
		t.Errorf("third record = %+v cands=%d", it3, len(l.GateCandidates()))
	}
	// Different issue → new item.
	other, _ := l.Record(Finding{Kind: "review", Issue: "another issue", Loc: "a.go:9"})
	if other.ID == "IMP-0001" || other.Recurrences != 1 {
		t.Errorf("new item = %+v", other)
	}
	// Empty kind/loc defaults.
	d, _ := l.Record(Finding{Issue: "no kind"})
	if d.Kind != "review" || d.Evidence != "review:1" {
		t.Errorf("defaults wrong: %+v", d)
	}
}

func TestNormalizeTruncates(t *testing.T) {
	long := strings.Repeat("ABC ", 40)
	if got := normalize(long); len([]rune(got)) != 80 {
		t.Errorf("normalize len = %d", len([]rune(got)))
	}
	if normalize("  A   B\tC ") != "a b c" {
		t.Errorf("normalize whitespace = %q", normalize("  A   B\tC "))
	}
}

func TestRejectEvidenceRequired(t *testing.T) {
	l, _ := openLedger(t)
	it, _ := l.Record(Finding{Issue: "x", Loc: "f.go:1"})
	var zero Item
	if err := zero.Reject("insufficient"); err == nil {
		t.Error("reject without file:line must error")
	}
	if err := l.Reject(it.ID, "not relevant"); err == nil {
		t.Error("ledger reject without evidence must error")
	}
	if err := l.Reject("IMP-9999", "x f.go:1"); err == nil {
		t.Error("unknown item must error")
	}
	if err := l.Reject(it.ID, "fixed by convention, see config.yaml:42"); err != nil {
		t.Errorf("reject with evidence failed: %v", err)
	}
	got, _ := l.Get(it.ID)
	if got.Status != StatusRejected || got.Reason == "" {
		t.Errorf("rejected item = %+v", got)
	}
	if err := l.Accept(it.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := l.Get(it.ID); got.Status != StatusAccepted {
		t.Errorf("accept failed: %+v", got)
	}
	if err := l.Accept("IMP-9999"); err == nil {
		t.Error("accept unknown must error")
	}
	if _, ok := l.Get("IMP-9999"); ok {
		t.Error("Get unknown must be false")
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	l, p := openLedger(t)
	_, _ = l.Record(Finding{Issue: "a", Loc: "x:1"})
	_, _ = l.Record(Finding{Issue: "a", Loc: "x:1"})
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(p)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o", info.Mode().Perm())
	}
	l2, err := Open(p, func() time.Time { return time.Time{} })
	if err != nil {
		t.Fatal(err)
	}
	if len(l2.Items) != 2 || len(l2.GateCandidates()) != 1 {
		t.Errorf("reload items=%d cands=%d", len(l2.Items), len(l2.GateCandidates()))
	}
	if l2.Path() != p {
		t.Errorf("path mismatch")
	}
}

func TestBatch(t *testing.T) {
	items := []Item{
		{ID: "IMP-0001", Title: "a", Status: StatusAccepted, Evidence: "x.go:1"},
		{ID: "IMP-0002", Title: "b", Status: StatusOpen, Evidence: "y.go:2"},
		{ID: "IMP-0003", Title: "c", Status: StatusAccepted, Evidence: "z.go:3"},
	}
	tk := Batch(items)
	if tk.Slug != "imp-batch" || !strings.Contains(tk.Title, "2 项") {
		t.Errorf("batch ticket = %+v", tk)
	}
	if len(tk.Acceptance) != 2 || len(tk.NotDo) < 2 {
		t.Errorf("acceptance=%d notdo=%d", len(tk.Acceptance), len(tk.NotDo))
	}
	if !strings.Contains(string(tk.Raw), "IMP-0001") {
		t.Errorf("raw missing item id")
	}
	empty := Batch(items[1:2])
	if !strings.Contains(empty.Title, "0 项") || len(empty.Acceptance) != 0 {
		t.Errorf("empty batch = %+v", empty)
	}
}

func TestRecurrenceIsPathInsensitive(t *testing.T) {
	l, _ := openLedger(t)
	if _, err := l.Record(Finding{Kind: "review", Issue: "changed file outside scope whitelist: a.txt", Loc: "a.txt:1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Record(Finding{Kind: "review", Issue: "changed file outside scope whitelist: b.txt", Loc: "b.txt:1"}); err != nil {
		t.Fatal(err)
	}
	cands := l.GateCandidates()
	if len(cands) != 1 {
		t.Fatalf("same defect class in a different file must still recur: %+v", l.Items)
	}
	if got := normalize("changed file outside scope whitelist: b.txt"); got != "changed file outside scope whitelist: <file>" {
		t.Errorf("normalize = %q", got)
	}
}

func TestWritePendingBatch(t *testing.T) {
	l, _ := openLedger(t)
	// accepted items (with evidence)
	it, _ := l.Record(Finding{Kind: "review", Issue: "changed file outside scope whitelist: a.txt", Loc: "a.txt:1"})
	if err := l.Accept(it.ID); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	queueRoot := filepath.Join(t.TempDir(), "queue")
	_ = os.MkdirAll(filepath.Join(queueRoot, "pending"), 0o755)
	created := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	path, err := l.WritePendingBatch(queueRoot, repo, "true", []string{"README.md"}, 5, created)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "2026-12-24-imp-batch.md" {
		t.Errorf("batch file = %s", path)
	}
	// the written ticket must parse and lint clean
	tk, err := ticket.Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if issues := tk.Validate(); len(issues) != 0 {
		t.Errorf("batch ticket has lint issues: %+v", issues)
	}
	if tk.Slug != "imp-batch" || tk.Repo != repo || len(tk.Acceptance) != 1 {
		t.Errorf("parsed batch ticket = %+v", tk)
	}
	// errors
	if _, err := l.WritePendingBatch(queueRoot, "", "true", []string{"README.md"}, 5, created); err == nil {
		t.Error("missing repo must error")
	}
	if _, err := l.WritePendingBatch(queueRoot, repo, "", []string{"README.md"}, 5, created); err == nil {
		t.Error("missing test_cmd must error")
	}
	if _, err := l.WritePendingBatch(queueRoot, repo, "true", nil, 5, created); err == nil {
		t.Error("missing scope must error")
	}
	// empty queue-root
	if _, err := l.WritePendingBatch("", repo, "true", []string{"README.md"}, 5, created); err == nil || !strings.Contains(err.Error(), "queue-root") {
		t.Errorf("empty queue-root must error, got %v", err)
	}
	// repo without .git
	nogit := t.TempDir()
	if _, err := l.WritePendingBatch(queueRoot, nogit, "true", []string{"README.md"}, 5, created); err == nil || !strings.Contains(err.Error(), "git repo") {
		t.Errorf("non-git repo must error, got %v", err)
	}
	// ledger with no accepted items
	l2, _ := openLedger(t)
	if _, err := l2.WritePendingBatch(queueRoot, repo, "true", []string{"README.md"}, 5, created); err == nil || !strings.Contains(err.Error(), "no accepted items") {
		t.Errorf("empty ledger must error with no accepted items, got %v", err)
	}
	// priority 0 defaults to 5 in the written frontmatter
	if _, err := l.WritePendingBatch(queueRoot, repo, "true", []string{"README.md"}, 0, created); err != nil {
		t.Fatal(err)
	}
	fm, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fm), "priority: 5") {
		t.Errorf("priority 0 must default to 5, frontmatter =\n%s", fm)
	}
	// YAML-special values survive the round trip (a `#` must not truncate).
	if _, err := l.WritePendingBatch(queueRoot, repo, "echo #hi", []string{"README.md"}, 5, created); err != nil {
		t.Fatal(err)
	}
	tk2, err := ticket.Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if tk2.TestCmd != "echo #hi" {
		t.Errorf("test_cmd truncated by YAML comment: %q", tk2.TestCmd)
	}
}
