package review

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wbkunlun/devagent/internal/state"
	"github.com/wbkunlun/devagent/internal/ticket"
)

func newAudit(t *testing.T) *state.Audit {
	t.Helper()
	a, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Append("run_start", nil, time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	return a
}

func reportFile(t *testing.T, slug string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), slug+".md")
	if err := os.WriteFile(p, []byte("# report "+slug+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStubReviewerApprove(t *testing.T) {
	a := newAudit(t)
	r := NewStubReviewer(a)
	in := ReviewInput{
		Ticket:       &ticket.Ticket{Slug: "simple-fix", Scope: []string{"README.md", "internal/"}},
		ChangedFiles: []string{"README.md", "internal/a.go"},
		Report:       reportFile(t, "simple-fix"),
		AuditRef:     a.Path(),
	}
	res, err := r.Review(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != VerdictApprove || len(res.Findings) != 0 || res.Reviewer == "" {
		t.Errorf("unexpected result: %+v", res)
	}
}

func TestStubReviewerScopeViolation(t *testing.T) {
	r := NewStubReviewer(newAudit(t))
	in := ReviewInput{
		Ticket:       &ticket.Ticket{Slug: "scope-violation", Scope: []string{"README.md"}},
		ChangedFiles: []string{"README.md", "other.txt"},
		Report:       reportFile(t, "scope-violation"),
	}
	res, err := r.Review(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != VerdictRequestChanges {
		t.Fatalf("verdict = %s, want request_changes", res.Verdict)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("findings = %+v", res.Findings)
	}
	f := res.Findings[0]
	if f.Severity != SeverityBlocking || f.Loc != "other.txt:1" || !strings.Contains(f.Issue, "outside scope") {
		t.Errorf("finding = %+v", f)
	}
	// Exact scope match and directory prefix allowed; "./" prefixes tolerated.
	if !scopeAllows([]string{"./README.md", "pkg/"}, "README.md") || !scopeAllows([]string{"pkg/"}, "pkg/x/y.go") {
		t.Errorf("scopeAllows false negatives")
	}
	if scopeAllows([]string{"pkg/"}, "pkgx/y.go") || scopeAllows(nil, "a") {
		t.Errorf("scopeAllows false positives")
	}
}

func TestStubReviewerReportChecks(t *testing.T) {
	r := NewStubReviewer(nil) // nil audit: chain check skipped
	tk := &ticket.Ticket{Slug: "alpha", Scope: []string{"README.md"}}
	// missing report path
	res, _ := r.Review(context.Background(), ReviewInput{Ticket: tk})
	if res.Verdict != VerdictRequestChanges || len(res.Findings) == 0 {
		t.Errorf("missing report must request changes: %+v", res)
	}
	// name without slug
	p := filepath.Join(t.TempDir(), "other-name.md")
	_ = os.WriteFile(p, []byte("x"), 0o644)
	res, _ = r.Review(context.Background(), ReviewInput{Ticket: tk, Report: p})
	if res.Verdict != VerdictRequestChanges || !strings.Contains(res.Findings[0].Issue, "slug") {
		t.Errorf("slug mismatch not flagged: %+v", res)
	}
	// name has slug but file missing
	res, _ = r.Review(context.Background(), ReviewInput{Ticket: tk, Report: filepath.Join(t.TempDir(), "alpha.md")})
	if res.Verdict != VerdictRequestChanges || !strings.Contains(res.Findings[0].Issue, "missing") {
		t.Errorf("missing report file not flagged: %+v", res)
	}
	// nil ticket
	res, _ = r.Review(context.Background(), ReviewInput{})
	if res.Verdict != VerdictRequestChanges || res.Findings[0].Severity != SeverityBlocking {
		t.Errorf("nil ticket must be blocking: %+v", res)
	}
}

func TestStubReviewerDetectsTamperedAudit(t *testing.T) {
	a := newAudit(t)
	raw, _ := os.ReadFile(a.Path())
	_ = os.WriteFile(a.Path(), []byte(strings.Replace(string(raw), "run_start", "run_xstart", 1)), 0o600)
	r := NewStubReviewer(a)
	res, err := r.Review(context.Background(), ReviewInput{
		Ticket: &ticket.Ticket{Slug: "s", Scope: []string{"a"}}, Report: reportFile(t, "s"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != VerdictRequestChanges {
		t.Fatalf("tampered audit must request changes: %+v", res)
	}
	if res.Findings[0].Severity != SeverityBlocking || !strings.Contains(res.Findings[0].Issue, "audit") {
		t.Errorf("finding = %+v", res.Findings[0])
	}
}

func TestSubprocessReviewerPlaceholder(t *testing.T) {
	r := SubprocessReviewer{Command: []string{"x"}}
	if _, err := r.Review(context.Background(), ReviewInput{}); err != ErrNotImplemented {
		t.Errorf("err = %v, want ErrNotImplemented", err)
	}
}
