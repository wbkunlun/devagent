// Package triage is the deterministic-first triage engine.
//
// Order of decisions for a round: deterministic rules (table-driven) → (only
// if every finding skipped the rules) ModelJudge (stub in the skeleton) →
// degraded counting (model failures trigger a cooldown) → escalate only with
// a mandatory snooze (the type signature forces it).
package triage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/wbkunlun/devagent/internal/state"
)

// Finding is one item to triage.
type Finding struct {
	Kind   string    `json:"kind"` // imp|alert|failed_run|timeout|unknown|env|empty_run|overload
	ID     string    `json:"id"`
	Detail string    `json:"detail,omitempty"`
	At     time.Time `json:"at,omitempty"`
}

// Decision is what the engine decides for a finding.
type Decision struct {
	Op        string `json:"op"` // reject|requeue|archive|ack|snooze|escalate
	Reason    string `json:"reason,omitempty"`
	SnoozeH   int    `json:"snooze_h,omitempty"`
	ByRule    string `json:"by_rule,omitempty"`
	FindingID string `json:"finding_id,omitempty"`
}

// Rule is one deterministic rule. bool reports whether it applies.
type Rule interface {
	ID() string
	Match(f Finding, s *state.Store) (Decision, bool)
}

// ModelJudge is the model fallback (deterministic stub in the skeleton).
type ModelJudge interface {
	Judge(ctx context.Context, findings []Finding) ([]Decision, error)
}

// Escalator sends a "needs a human" escalation. snoozeHours is a required
// argument on purpose: an escalation without a snooze cannot compile.
type Escalator interface {
	Escalate(f Finding, d Decision, snoozeHours int) error
}

// Config tunes the engine.
type Config struct {
	CooldownRounds int // consecutive model failures before a cooldown (default 12)
	DefaultSnoozeH int // default auto-snooze hours (default 12)
}

// Rule IDs.
const (
	RuleDuplicate = "duplicate_reject"
	RuleTimeout   = "timeout_requeue"
	RuleEnv       = "env_requeue"
	RuleEmptyRun  = "empty_run_archive"
	RuleOverload  = "overload_escalate"
	RuleStale     = "stale_archive"
)

func snoozeKey(f Finding) string { return f.Kind + ":" + f.ID }

// ---------- deterministic rules ----------

type duplicateRule struct{}

func (duplicateRule) ID() string { return RuleDuplicate }
func (duplicateRule) Match(f Finding, s *state.Store) (Decision, bool) {
	if f.Kind == "imp" && s != nil && s.SeenBefore(f.ID) {
		return Decision{Op: "reject", Reason: "duplicate imp already handled"}, true
	}
	return Decision{}, false
}

type timeoutRule struct{}

func (timeoutRule) ID() string { return RuleTimeout }
func (timeoutRule) Match(f Finding, _ *state.Store) (Decision, bool) {
	if f.Kind == "timeout" {
		return Decision{Op: "requeue", Reason: "timeout → requeue for retry"}, true
	}
	return Decision{}, false
}

type envRule struct{}

func (envRule) ID() string { return RuleEnv }
func (envRule) Match(f Finding, _ *state.Store) (Decision, bool) {
	if f.Kind == "env" {
		return Decision{Op: "requeue", Reason: "environment issue → requeue"}, true
	}
	return Decision{}, false
}

type emptyRunRule struct{}

func (emptyRunRule) ID() string { return RuleEmptyRun }
func (emptyRunRule) Match(f Finding, _ *state.Store) (Decision, bool) {
	if f.Kind == "empty_run" {
		return Decision{Op: "archive", Reason: "empty run (no work done)"}, true
	}
	return Decision{}, false
}

type overloadRule struct{}

func (overloadRule) ID() string { return RuleOverload }
func (overloadRule) Match(f Finding, _ *state.Store) (Decision, bool) {
	if f.Kind == "overload" {
		return Decision{Op: "escalate", Reason: "workload exceeds budget — needs a human decision", SnoozeH: 12}, true
	}
	return Decision{}, false
}

type staleRule struct {
	MaxAge time.Duration
}

func (staleRule) ID() string { return RuleStale }
func (r staleRule) Match(f Finding, s *state.Store) (Decision, bool) {
	if f.Kind != "failed_run" && f.Kind != "unknown" {
		return Decision{}, false
	}
	if f.At.IsZero() || s == nil {
		return Decision{}, false
	}
	max := r.MaxAge
	if max <= 0 {
		max = 7 * 24 * time.Hour
	}
	if s.Now().Sub(f.At) >= max {
		return Decision{Op: "archive", Reason: "stale item older than max age"}, true
	}
	return Decision{}, false
}

// DefaultRules returns the deterministic rule table in evaluation order.
func DefaultRules() []Rule {
	return []Rule{
		duplicateRule{},
		timeoutRule{},
		envRule{},
		emptyRunRule{},
		overloadRule{},
		staleRule{MaxAge: 7 * 24 * time.Hour},
	}
}

// ---------- model stub ----------

// StubJudge is the deterministic model-judge stub. By default it snoozes
// every finding; tests can inject Decisions or Err to exercise the fail paths.
type StubJudge struct {
	Decisions []Decision
	Err       error
	Calls     int
}

func (s *StubJudge) Judge(_ context.Context, findings []Finding) ([]Decision, error) {
	s.Calls++
	if s.Err != nil {
		return nil, s.Err
	}
	if s.Decisions != nil {
		return append([]Decision(nil), s.Decisions...), nil
	}
	out := make([]Decision, 0, len(findings))
	for _, f := range findings {
		out = append(out, Decision{Op: "snooze", SnoozeH: 12, Reason: "stub judge: manual review", ByRule: "model-stub", FindingID: f.ID})
	}
	return out, nil
}

// ---------- escalator ----------

// AuditEscalator records escalations: it stores a snooze (the anti-spam
// enforcement) and appends an audit event.
type AuditEscalator struct {
	Store *state.Store
	Audit *state.Audit
}

func (e *AuditEscalator) Escalate(f Finding, d Decision, snoozeHours int) error {
	if snoozeHours <= 0 {
		return errors.New("triage: escalate requires snoozeHours > 0")
	}
	if e.Store == nil {
		return errors.New("triage: escalator requires a store")
	}
	if err := e.Store.SetSnooze(snoozeKey(f), time.Duration(snoozeHours)*time.Hour, d.Reason); err != nil {
		return err
	}
	if e.Audit != nil {
		if _, err := e.Audit.Append("escalate", map[string]any{
			"kind": f.Kind, "id": f.ID, "reason": d.Reason, "snooze_h": snoozeHours,
		}, e.Store.Now()); err != nil {
			return err
		}
	}
	return nil
}

// ---------- engine ----------

// Engine runs one triage round.
type Engine struct {
	Config    Config
	Rules     []Rule
	Judge     ModelJudge
	Escalator Escalator
	Store     *state.Store
	Audit     *state.Audit
}

// NewEngine constructs an Engine with defaults filled in.
func NewEngine(cfg Config, rules []Rule, judge ModelJudge, esc Escalator, store *state.Store, audit *state.Audit) *Engine {
	if cfg.CooldownRounds <= 0 {
		cfg.CooldownRounds = 12
	}
	if cfg.DefaultSnoozeH <= 0 {
		cfg.DefaultSnoozeH = 12
	}
	if rules == nil {
		rules = DefaultRules()
	}
	return &Engine{Config: cfg, Rules: rules, Judge: judge, Escalator: esc, Store: store, Audit: audit}
}

// RunRound evaluates all findings: deterministic rules first, model judge for
// the rest (with degraded counting / cooldown), snooze enforcement for
// escalations, then persists the store.
func (e *Engine) RunRound(ctx context.Context, findings []Finding) ([]Decision, error) {
	if e.Store == nil {
		return nil, errors.New("triage: nil store")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var decisions []Decision
	var dFindings []Finding

	skipModel := false
	if e.Store.InCooldown() {
		skipModel = true
		e.Store.DecCooldown()
	}

	var unresolved []Finding
	for _, f := range findings {
		if e.Store.IsSnoozed(snoozeKey(f)) {
			continue
		}
		matched := false
		for _, r := range e.Rules {
			if d, ok := r.Match(f, e.Store); ok {
				if d.ByRule == "" {
					d.ByRule = r.ID()
				}
				if d.FindingID == "" {
					d.FindingID = f.ID
				}
				decisions = append(decisions, d)
				dFindings = append(dFindings, f)
				matched = true
				break
			}
		}
		if !matched {
			unresolved = append(unresolved, f)
		}
	}

	if len(unresolved) > 0 {
		degraded := ""
		var modelDecs []Decision
		if skipModel || e.Judge == nil {
			degraded = "model cooling down"
		} else {
			decs, err := e.Judge.Judge(ctx, unresolved)
			if err != nil {
				e.Store.RecordModelFail()
				degraded = "model judge failed: " + err.Error()
				if e.Store.Data.ModelFailStreak >= e.Config.CooldownRounds {
					e.Store.EnterCooldown(e.Config.CooldownRounds)
				}
			} else {
				e.Store.ResetModelFail()
				modelDecs = decs
			}
		}
		if degraded != "" {
			if e.Audit != nil {
				_, _ = e.Audit.Append("model_degraded", map[string]any{"reason": degraded, "unresolved": len(unresolved)}, e.Store.Now())
			}
			for _, f := range unresolved {
				decisions = append(decisions, Decision{Op: "snooze", SnoozeH: e.Config.DefaultSnoozeH, Reason: degraded, ByRule: "degraded", FindingID: f.ID})
				dFindings = append(dFindings, f)
			}
		} else {
			for i, f := range unresolved {
				var d Decision
				if i < len(modelDecs) {
					d = modelDecs[i]
				} else {
					d = Decision{Op: "snooze", SnoozeH: e.Config.DefaultSnoozeH, Reason: "model left unresolved: auto snooze"}
				}
				if d.ByRule == "" {
					d.ByRule = "model"
				}
				if d.FindingID == "" {
					d.FindingID = f.ID
				}
				decisions = append(decisions, d)
				dFindings = append(dFindings, f)
			}
		}
	}

	for i := range decisions {
		d := &decisions[i]
		f := dFindings[i]
		switch d.Op {
		case "escalate":
			if d.SnoozeH <= 0 {
				return decisions, fmt.Errorf("triage: escalate decision for %s requires SnoozeH > 0", d.FindingID)
			}
			if e.Escalator == nil {
				return decisions, errors.New("triage: escalate decision without an escalator")
			}
			if err := e.Escalator.Escalate(f, *d, d.SnoozeH); err != nil {
				return decisions, err
			}
		case "snooze":
			h := d.SnoozeH
			if h <= 0 {
				h = e.Config.DefaultSnoozeH
				d.SnoozeH = h
			}
			if err := e.Store.SetSnooze(snoozeKey(f), time.Duration(h)*time.Hour, d.Reason); err != nil {
				return decisions, err
			}
		case "reject":
			if d.Reason == "" {
				return decisions, errors.New("triage: reject requires a reviewable reason")
			}
		}
		// 同一 imp 只要拿到过任何决策就算"已见"：下周目再出现时
		// duplicate_reject 规则才会命中（否则该规则永远不可达）。
		if f.Kind == "imp" {
			e.Store.MarkSeen(f.ID)
		}
	}

	if e.Audit != nil {
		_, _ = e.Audit.Append("triage_round", map[string]any{
			"findings": len(findings), "decisions": len(decisions),
		}, e.Store.Now())
	}
	if err := e.Store.Save(); err != nil {
		return decisions, err
	}
	return decisions, nil
}
