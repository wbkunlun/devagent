package llm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wbkunlun/devagent/internal/gate"
	"github.com/wbkunlun/devagent/internal/state"
)

func findEvent(t *testing.T, recs []state.Record, event string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, r := range recs {
		if r.Event == event {
			out = append(out, r.Data)
		}
	}
	return out
}

// num reads a numeric audit field (JSON decode yields float64).
func num(t *testing.T, d map[string]any, key string, want float64) {
	t.Helper()
	v, ok := d[key].(float64)
	if !ok {
		t.Fatalf("field %q not numeric: %v", key, d[key])
	}
	if v != want {
		t.Fatalf("field %q = %v, want %v", key, v, want)
	}
}

func TestAccountingEmitsModelCall(t *testing.T) {
	audit, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clk := gate.NewFakeClock(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	resp := Response{Text: "ok", Usage: Usage{Input: 100, CacheCreation: 20, CacheRead: 800, Output: 50}}
	c := AccountingClient{
		Next: &stubClient{resp: resp}, Audit: audit, Clock: clk,
		Label: "review", TokenBudget: 1000,
	}
	got, err := c.Complete(context.Background(), Request{Model: "claude-opus-5-6", System: "s"})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if got.Text != "ok" {
		t.Fatalf("accounting must not alter the response: %+v", got)
	}

	recs, err := audit.Records()
	if err != nil {
		t.Fatal(err)
	}
	calls := findEvent(t, recs, "model_call")
	if len(calls) != 1 {
		t.Fatalf("model_call events = %d, want 1", len(calls))
	}
	d := calls[0]
	if d["label"] != "review" || d["model"] != "claude-opus-5-6" {
		t.Fatalf("model_call labels = %v", d)
	}
	num(t, d, "input", 100)
	num(t, d, "cache_creation", 20)
	num(t, d, "cache_read", 800)
	num(t, d, "output", 50)
	num(t, d, "prompt_tokens", 920)
	num(t, d, "budget", 1000)
	if len(findEvent(t, recs, "token_budget_warn")) != 0 {
		t.Fatal("no token_budget_warn expected under budget")
	}
}

func TestAccountingWarnsOverBudget(t *testing.T) {
	audit, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clk := gate.NewFakeClock(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	resp := Response{Usage: Usage{Input: 100, CacheCreation: 20, CacheRead: 800}}
	c := AccountingClient{
		Next: &stubClient{resp: resp}, Audit: audit, Clock: clk,
		Label: "review", TokenBudget: 900,
	}
	if _, err := c.Complete(context.Background(), Request{Model: "m", System: "s"}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	recs, _ := audit.Records()
	warns := findEvent(t, recs, "token_budget_warn")
	if len(warns) != 1 {
		t.Fatalf("token_budget_warn events = %d, want 1", len(warns))
	}
	if warns[0]["label"] != "review" {
		t.Fatalf("warn label = %v", warns[0]["label"])
	}
	num(t, warns[0], "prompt_tokens", 920)
	num(t, warns[0], "budget", 900)
}

func TestAccountingNilAuditAndClockAreSafe(t *testing.T) {
	c := AccountingClient{Next: &stubClient{resp: Response{Text: "ok"}}}
	if _, err := c.Complete(context.Background(), Request{Model: "m", System: "s"}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	withAudit := AccountingClient{Next: &stubClient{resp: Response{Text: "ok"}}, Audit: nil, Clock: nil}
	if _, err := withAudit.Complete(context.Background(), Request{Model: "m", System: "s"}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	audit, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	noClock := AccountingClient{Next: &stubClient{resp: Response{Text: "ok"}}, Audit: audit, Clock: nil}
	if _, err := noClock.Complete(context.Background(), Request{Model: "m", System: "s"}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	recs, _ := audit.Records()
	if len(findEvent(t, recs, "model_call")) != 0 {
		t.Fatal("nil clock must not emit audit events")
	}
}

func TestAccountingRecordsError(t *testing.T) {
	audit, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := AccountingClient{Next: &stubClient{err: errors.New("boom")}, Audit: audit, Clock: gate.NewFakeClock(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))}
	if _, err := c.Complete(context.Background(), Request{Model: "m", System: "s"}); err == nil {
		t.Fatal("want passthrough error")
	}
	recs, _ := audit.Records()
	calls := findEvent(t, recs, "model_call")
	if len(calls) != 1 || calls[0]["error"] != "boom" {
		t.Fatalf("model_call with error = %v", calls)
	}
}
