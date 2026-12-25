package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/wbkunlun/devagent/internal/llm"
	"github.com/wbkunlun/devagent/internal/prompt"
)

// DefaultReviewRole is the reviewer role tail: the only layer that differs
// between the coding call and the review call of the same ticket, which is
// what lets both calls share the cached prefix.
const DefaultReviewRole = `You are the independent reviewer (author != reviewer). ` +
	`You are read-only: never edit the workspace, commit, or push. ` +
	`Judge the diff against the ticket's acceptance criteria and scope only. ` +
	`Return ONLY a JSON object, no prose: ` +
	`{"verdict":"approve|request_changes","findings":[{"severity":"blocking|major|minor|nit",` +
	`"loc":"file:line","issue":"...","suggestion":"..."}]}`

// ApiReviewer drives the model-review seam: the prompt is built in byte-stable
// layers (static system prefix + ticket layer + role tail), the call goes
// through llm.Client (record/replay fixtures in tests and CI), and the verdict
// is parsed strictly. It stays read-only by construction — ReviewInput carries
// no workspace write handle — and keeps the reviewer's own context, honoring
// the red line: author != reviewer. It is never the default reviewer; wiring
// it into a runner is an explicit, credential-gated decision.
type ApiReviewer struct {
	Client llm.Client
	Model  string
	System string // static layer: byte-frozen across reviews of every ticket
	Role   string // role tail override; defaults to DefaultReviewRole
}

// Review implements Reviewer.
func (r *ApiReviewer) Review(ctx context.Context, in ReviewInput) (ReviewResult, error) {
	if r.Client == nil {
		return ReviewResult{}, errors.New("review: api reviewer needs a client")
	}
	if r.Model == "" {
		return ReviewResult{}, errors.New("review: api reviewer needs an explicit model")
	}
	if in.Ticket == nil {
		return ReviewResult{}, errors.New("review: api reviewer requires a ticket")
	}
	role := r.Role
	if role == "" {
		role = DefaultReviewRole
	}
	spec := prompt.Spec{
		Static: []string{r.System},
		Ticket: []string{userBlock(in)},
		Role:   []string{role},
	}
	p, err := spec.Render()
	if err != nil {
		return ReviewResult{}, fmt.Errorf("review: prompt: %w", err)
	}
	// The Messages API accepts only user/assistant turns, so the role tail
	// rides in the top-level system field together with the static layer
	// instead of a mid-conversation "system" message (which every
	// Anthropic-compatible endpoint rejects with a 400). Both layers are
	// byte-stable, so the cacheable prefix still ends at the static layer.
	system := p.Layer(prompt.LayerStatic)
	if tail := p.Layer(prompt.LayerRole); tail != "" {
		system += "\n\n" + tail
	}
	req := llm.Request{
		Model:  r.Model,
		System: system,
		Messages: []llm.Message{
			{Role: "user", Text: p.Layer(prompt.LayerTicket)},
		},
	}
	resp, err := r.Client.Complete(ctx, req)
	if err != nil {
		return ReviewResult{}, fmt.Errorf("review: model call: %w", err)
	}
	return parseVerdict(resp.Text, "api:"+r.Model)
}

// userBlock renders the ticket layer: fixed field order, stable ticket fields
// only (no timestamps, no raw body), changed files, then the diff.
func userBlock(in ReviewInput) string {
	t := in.Ticket
	var b strings.Builder
	fmt.Fprintf(&b, "Ticket: %s\nTitle: %s\nRepo: %s\nTestCmd: %s\n",
		t.Slug, t.Title, t.Repo, t.TestCmd)
	fmt.Fprintf(&b, "Scope: %s\n", strings.Join(t.Scope, ", "))
	if len(t.Acceptance) > 0 {
		b.WriteString("Acceptance:\n")
		for _, a := range t.Acceptance {
			fmt.Fprintf(&b, "  %s\n", a)
		}
	}
	if len(t.NotDo) > 0 {
		b.WriteString("Not doing:\n")
		for _, nd := range t.NotDo {
			fmt.Fprintf(&b, "  %s\n", nd)
		}
	}
	if len(in.ChangedFiles) > 0 {
		b.WriteString("Changed files:\n")
		for _, f := range in.ChangedFiles {
			fmt.Fprintf(&b, "  %s\n", f)
		}
	}
	b.WriteString("\nDiff:\n")
	b.WriteString(in.Diff)
	return b.String()
}

// parseVerdict strictly parses the model's verdict: JSON only, verdict enum
// enforced, every finding loc must be file:line shaped.
func parseVerdict(text, reviewer string) (ReviewResult, error) {
	var v struct {
		Verdict  Verdict         `json:"verdict"`
		Findings []ReviewFinding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &v); err != nil {
		return ReviewResult{}, fmt.Errorf("review: verdict is not valid JSON: %w", err)
	}
	switch v.Verdict {
	case VerdictApprove, VerdictRequestChanges:
	default:
		return ReviewResult{}, fmt.Errorf("review: invalid verdict %q", v.Verdict)
	}
	for _, f := range v.Findings {
		if !strings.Contains(f.Loc, ":") {
			return ReviewResult{}, fmt.Errorf("review: finding loc must be file:line shaped, got %q", f.Loc)
		}
	}
	return ReviewResult{Verdict: v.Verdict, Findings: v.Findings, Reviewer: reviewer}, nil
}
