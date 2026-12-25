package llm

import (
	"context"

	"github.com/wbkunlun/devagent/internal/gate"
	"github.com/wbkunlun/devagent/internal/state"
)

// AccountingClient meters every call into the audit chain: one model_call
// event carrying the usage identity (input / cache_creation / cache_read /
// output / prompt_tokens), plus token_budget_warn when the prompt tokens
// exceed TokenBudget — the token-side mirror of the runner's
// verify_budget_warn. Audit appends are best-effort, matching the runner
// convention; a nil Audit or Clock disables metering for that side.
type AccountingClient struct {
	Next        Client
	Audit       *state.Audit
	Clock       gate.Clock
	Label       string // call-site label, e.g. "review"
	TokenBudget int    // prompt tokens per call; 0 disables the warn
}

// Complete calls Next and records the usage.
func (c AccountingClient) Complete(ctx context.Context, req Request) (Response, error) {
	resp, err := c.Next.Complete(ctx, req)
	if c.Audit == nil || c.Clock == nil {
		return resp, err
	}
	u := resp.Usage
	data := map[string]any{
		"label":          c.Label,
		"model":          req.Model,
		"input":          u.Input,
		"cache_creation": u.CacheCreation,
		"cache_read":     u.CacheRead,
		"output":         u.Output,
		"prompt_tokens":  u.PromptTokens(),
		"budget":         c.TokenBudget,
	}
	if err != nil {
		data["error"] = err.Error()
	}
	_, _ = c.Audit.Append("model_call", data, c.Clock.Now())
	if c.TokenBudget > 0 && u.PromptTokens() > c.TokenBudget {
		_, _ = c.Audit.Append("token_budget_warn", map[string]any{
			"label": c.Label, "model": req.Model,
			"prompt_tokens": u.PromptTokens(), "budget": c.TokenBudget,
		}, c.Clock.Now())
	}
	return resp, err
}
