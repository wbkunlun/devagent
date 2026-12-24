// Package review implements the independent-review stage.
//
// Iron rule: author != reviewer. The reviewer runs with its own context, is
// read-only (it never edits the workspace, commits or pushes), and produces
// only findings plus a verdict. The skeleton ships StubReviewer, a
// deterministic checker; SubprocessReviewer is a placeholder for a headless
// agent reviewer that must run in its own process (fresh context).
package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/wbkunlun/devagent/internal/state"
	"github.com/wbkunlun/devagent/internal/ticket"
)

// Severity values for ReviewFinding.
const (
	SeverityBlocking = "blocking"
	SeverityMajor    = "major"
	SeverityMinor    = "minor"
	SeverityNit      = "nit"
)

// Verdict is the review outcome that controls the archive destination.
type Verdict string

const (
	VerdictApprove        Verdict = "approve"
	VerdictRequestChanges Verdict = "request_changes"
)

// ErrNotImplemented marks the placeholder reviewer.
var ErrNotImplemented = errors.New("review: subprocess reviewer not implemented in skeleton")

// ReviewInput is everything a reviewer may look at. It contains no workspace
// write handle by construction: the reviewer is read-only.
type ReviewInput struct {
	Ticket       *ticket.Ticket
	Diff         string   // unified diff produced by the run
	ChangedFiles []string // files changed relative to the pre-run HEAD
	Report       string   // path to the run report (must contain the slug)
	AuditRef     string   // path to the audit chain the reviewer may verify
}

// ReviewFinding is one located issue. Loc must be file:line shaped.
type ReviewFinding struct {
	Severity   string `json:"severity"`
	Loc        string `json:"loc"`
	Issue      string `json:"issue"`
	Suggestion string `json:"suggestion,omitempty"`
}

// ReviewResult is the reviewer's output.
type ReviewResult struct {
	Verdict  Verdict         `json:"verdict"`
	Findings []ReviewFinding `json:"findings"`
	Reviewer string          `json:"reviewer"`
}

// Reviewer is the independent-review contract.
type Reviewer interface {
	Review(ctx context.Context, in ReviewInput) (ReviewResult, error)
}

// StubReviewer is the deterministic skeleton reviewer. It checks things a
// machine can decide: audit-chain integrity, report naming/existence, and
// whether every changed file is inside the ticket's scope whitelist.
type StubReviewer struct {
	Audit *state.Audit
}

// NewStubReviewer builds the default stub reviewer.
func NewStubReviewer(audit *state.Audit) *StubReviewer { return &StubReviewer{Audit: audit} }

// Review implements Reviewer.
func (r *StubReviewer) Review(_ context.Context, in ReviewInput) (ReviewResult, error) {
	findings := []ReviewFinding{}

	if r.Audit != nil {
		if err := r.Audit.Verify(); err != nil {
			findings = append(findings, ReviewFinding{
				Severity:   SeverityBlocking,
				Loc:        "audit:1",
				Issue:      "audit chain does not verify: " + err.Error(),
				Suggestion: "do not archive until the audit chain verifies",
			})
		}
	}

	if in.Ticket == nil {
		findings = append(findings, ReviewFinding{
			Severity: SeverityBlocking, Loc: "ticket:1",
			Issue: "missing ticket in review input", Suggestion: "provide the ticket",
		})
	} else {
		slug := in.Ticket.Slug
		if in.Report == "" {
			findings = append(findings, ReviewFinding{
				Severity: SeverityMajor, Loc: "report:1",
				Issue: "missing run report", Suggestion: "the runner must write reports/<slug>.md before review",
			})
		} else {
			if !strings.Contains(filepath.Base(in.Report), slug) {
				findings = append(findings, ReviewFinding{
					Severity: SeverityMajor, Loc: "report:1",
					Issue: "report name does not contain the ticket slug", Suggestion: "name the report with the slug",
				})
			}
			if _, err := os.Stat(in.Report); err != nil {
				findings = append(findings, ReviewFinding{
					Severity: SeverityMajor, Loc: "report:1",
					Issue: "report file is missing: " + in.Report, Suggestion: "write the report before review",
				})
			}
		}
		for _, f := range in.ChangedFiles {
			if !scopeAllows(in.Ticket.Scope, f) {
				findings = append(findings, ReviewFinding{
					Severity:   SeverityBlocking,
					Loc:        f + ":1",
					Issue:      "changed file outside scope whitelist: " + f,
					Suggestion: "revert the out-of-scope change or extend scope in the ticket",
				})
			}
		}
	}

	verdict := VerdictApprove
	for _, f := range findings {
		if f.Severity == SeverityBlocking || f.Severity == SeverityMajor {
			verdict = VerdictRequestChanges
			break
		}
	}
	return ReviewResult{Verdict: verdict, Findings: findings, Reviewer: "stub:deterministic"}, nil
}

func scopeAllows(scope []string, file string) bool {
	file = strings.TrimPrefix(strings.TrimSpace(file), "./")
	for _, s := range scope {
		s = strings.TrimPrefix(strings.TrimSpace(s), "./")
		if s == "" {
			continue
		}
		if file == s {
			return true
		}
		prefix := strings.TrimSuffix(s, "/") + "/"
		if strings.HasPrefix(file, prefix) {
			return true
		}
	}
	return false
}

// SubprocessReviewer is a placeholder for a headless agent reviewer. When
// implemented it must run in a separate process (fresh session, no author
// context, read-only workspace) and return findings only.
type SubprocessReviewer struct {
	Command []string
}

func (SubprocessReviewer) Review(_ context.Context, _ ReviewInput) (ReviewResult, error) {
	return ReviewResult{}, ErrNotImplemented
}
