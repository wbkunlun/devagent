package triage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wbkunlun/devagent/internal/notify"
	"github.com/wbkunlun/devagent/internal/queue"
	"github.com/wbkunlun/devagent/internal/state"
)

func newStore(t *testing.T, now time.Time) (*state.Store, *state.Audit) {
	t.Helper()
	st, err := state.Open(t.TempDir(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	audit, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return st, audit
}

func TestRules(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st, _ := newStore(t, now)
	st.MarkSeen("imp-42")

	// duplicate
	d, ok := (duplicateRule{}).Match(Finding{Kind: "imp", ID: "imp-42"}, st)
	if !ok || d.Op != "reject" {
		t.Errorf("duplicate rule = %+v %v", d, ok)
	}
	if _, ok := (duplicateRule{}).Match(Finding{Kind: "imp", ID: "imp-1"}, st); ok {
		t.Errorf("unseen imp must not match")
	}
	if (duplicateRule{}).ID() != RuleDuplicate {
		t.Errorf("id")
	}
	// timeout
	if d, ok := (timeoutRule{}).Match(Finding{Kind: "timeout", ID: "1"}, st); !ok || d.Op != "requeue" {
		t.Errorf("timeout rule = %+v", d)
	}
	if _, ok := (timeoutRule{}).Match(Finding{Kind: "env", ID: "1"}, st); ok {
		t.Errorf("timeout rule should not match env")
	}
	// env
	if d, ok := (envRule{}).Match(Finding{Kind: "env", ID: "1"}, st); !ok || d.Op != "requeue" {
		t.Errorf("env rule = %+v", d)
	}
	// empty_run
	if d, ok := (emptyRunRule{}).Match(Finding{Kind: "empty_run", ID: "1"}, st); !ok || d.Op != "archive" {
		t.Errorf("empty_run rule = %+v", d)
	}
	// overload → escalate with snooze
	if d, ok := (overloadRule{}).Match(Finding{Kind: "overload", ID: "1"}, st); !ok || d.Op != "escalate" || d.SnoozeH != 12 {
		t.Errorf("overload rule = %+v", d)
	}
	// stale
	sr := staleRule{MaxAge: 7 * 24 * time.Hour}
	old := Finding{Kind: "failed_run", ID: "1", At: now.Add(-8 * 24 * time.Hour)}
	if d, ok := sr.Match(old, st); !ok || d.Op != "archive" {
		t.Errorf("stale rule = %+v", d)
	}
	recent := Finding{Kind: "failed_run", ID: "2", At: now.Add(-time.Hour)}
	if _, ok := sr.Match(recent, st); ok {
		t.Errorf("recent finding must not be stale")
	}
	if _, ok := sr.Match(Finding{Kind: "timeout", At: now.Add(-99 * time.Hour)}, st); ok {
		t.Errorf("wrong kind must not match stale")
	}
	if _, ok := sr.Match(Finding{Kind: "unknown"}, st); ok {
		t.Errorf("zero At must not match stale")
	}
	if sr.ID() != RuleStale {
		t.Errorf("id")
	}
	if _, ok := (staleRule{}).Match(Finding{Kind: "unknown", At: now.Add(-8 * 24 * time.Hour)}, st); !ok {
		t.Errorf("default MaxAge should be 7d")
	}
	if _, ok := sr.Match(old, nil); ok {
		t.Errorf("nil store must not match")
	}
	if len(DefaultRules()) != 6 {
		t.Errorf("default rules count = %d", len(DefaultRules()))
	}
}

func TestEngineDeterministicAndEscalate(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st, audit := newStore(t, now)
	judge := &StubJudge{}
	esc := &AuditEscalator{Store: st, Audit: audit}
	eng := NewEngine(Config{}, nil, judge, esc, st, audit)

	findings := []Finding{
		{Kind: "timeout", ID: "t1", At: now},
		{Kind: "overload", ID: "o1", At: now},
		{Kind: "unknown", ID: "u1", At: now},
	}
	decs, err := eng.RunRound(context.Background(), findings)
	if err != nil {
		t.Fatal(err)
	}
	if len(decs) != 3 {
		t.Fatalf("decisions = %+v", decs)
	}
	ops := map[string]Decision{}
	for _, d := range decs {
		ops[d.FindingID] = d
	}
	if ops["t1"].Op != "requeue" || ops["t1"].ByRule != RuleTimeout {
		t.Errorf("timeout decision = %+v", ops["t1"])
	}
	if ops["o1"].Op != "escalate" || ops["o1"].SnoozeH != 12 || ops["o1"].ByRule != RuleOverload {
		t.Errorf("overload decision = %+v", ops["o1"])
	}
	if ops["u1"].Op != "snooze" || ops["u1"].ByRule != "model-stub" {
		t.Errorf("unknown decision = %+v", ops["u1"])
	}
	if judge.Calls != 1 {
		t.Errorf("judge calls = %d", judge.Calls)
	}
	if !st.IsSnoozed("overload:o1") || !st.IsSnoozed("unknown:u1") {
		t.Errorf("expected snoozes for escalated + judged items")
	}
	// Second round: snoozed findings are skipped; timeout requeues again.
	decs2, err := eng.RunRound(context.Background(), findings)
	if err != nil {
		t.Fatal(err)
	}
	if len(decs2) != 1 || decs2[0].FindingID != "t1" {
		t.Errorf("second round = %+v", decs2)
	}
	// Audit has escalate + triage_round events and verifies.
	if err := audit.Verify(); err != nil {
		t.Fatal(err)
	}
	names := map[string]int{}
	recs, _ := audit.Records()
	for _, r := range recs {
		names[r.Event]++
	}
	if names["escalate"] != 1 || names["triage_round"] != 2 {
		t.Errorf("audit events = %v", names)
	}
}

func TestEscalateRequiresSnooze(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st, audit := newStore(t, now)
	badRule := ruleFunc(func(f Finding, s *state.Store) (Decision, bool) {
		return Decision{Op: "escalate", Reason: "no snooze"}, true
	})
	eng := NewEngine(Config{}, []Rule{badRule}, nil, &AuditEscalator{Store: st, Audit: audit}, st, audit)
	if _, err := eng.RunRound(context.Background(), []Finding{{Kind: "x", ID: "1"}}); err == nil || !strings.Contains(err.Error(), "SnoozeH") {
		t.Errorf("expected SnoozeH error, got %v", err)
	}
	// nil escalator → error too
	eng2 := NewEngine(Config{}, []Rule{badRule}, nil, nil, st, audit)
	if _, err := eng2.RunRound(context.Background(), []Finding{{Kind: "x", ID: "1"}}); err == nil {
		t.Errorf("expected escalator error")
	}
	// runtime guard on the escalator itself
	if err := (&AuditEscalator{Store: st}).Escalate(Finding{Kind: "x", ID: "1"}, Decision{Op: "escalate"}, 0); err == nil {
		t.Errorf("Escalate(0) must error")
	}
	if err := (&AuditEscalator{}).Escalate(Finding{Kind: "x", ID: "1"}, Decision{Op: "escalate"}, 1); err == nil {
		t.Errorf("nil store must error")
	}
}

type ruleFunc func(f Finding, s *state.Store) (Decision, bool)

func (r ruleFunc) ID() string { return "custom" }
func (r ruleFunc) Match(f Finding, s *state.Store) (Decision, bool) {
	return r(f, s)
}

func TestModelDegradedAndCooldown(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st, audit := newStore(t, now)
	judge := &StubJudge{Err: errors.New("timeout")}
	esc := &AuditEscalator{Store: st, Audit: audit}
	eng := NewEngine(Config{CooldownRounds: 2, DefaultSnoozeH: 6}, nil, judge, esc, st, audit)
	f := []Finding{{Kind: "unknown", ID: "u1", At: now}}
	decs, err := eng.RunRound(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if len(decs) != 1 || decs[0].Op != "snooze" || decs[0].ByRule != "degraded" || decs[0].SnoozeH != 6 {
		t.Errorf("degraded decision = %+v", decs)
	}
	if st.Data.ModelFailStreak != 1 || st.InCooldown() {
		t.Errorf("streak=%d cooldown=%v", st.Data.ModelFailStreak, st.InCooldown())
	}
	// The finding got auto-snoozed, so a second round has nothing to do.
	decs2, _ := eng.RunRound(context.Background(), f)
	if len(decs2) != 0 {
		t.Errorf("snoozed finding should be skipped: %+v", decs2)
	}
	// A fresh finding triggers the second failure → cooldown of 2 rounds.
	f2 := []Finding{{Kind: "unknown", ID: "u2", At: now}}
	decs3, _ := eng.RunRound(context.Background(), f2)
	if len(decs3) != 1 || decs3[0].ByRule != "degraded" {
		t.Errorf("second degraded = %+v", decs3)
	}
	if !st.InCooldown() || st.Data.ModelCooldown != 2 {
		t.Errorf("cooldown not entered: %+v", st.Data)
	}
	callsAfter := judge.Calls
	// Next round: cooldown → judge skipped, counter decremented.
	f3 := []Finding{{Kind: "unknown", ID: "u3", At: now}}
	decs4, _ := eng.RunRound(context.Background(), f3)
	if len(decs4) != 1 || decs4[0].ByRule != "degraded" || judge.Calls != callsAfter {
		t.Errorf("cooldown round = %+v calls=%d", decs4, judge.Calls)
	}
	if st.Data.ModelCooldown != 1 {
		t.Errorf("cooldown should decrement to 1, got %d", st.Data.ModelCooldown)
	}
	// Restore the model and drain the cooldown; a successful call resets streak.
	judge.Err = nil
	_, _ = eng.RunRound(context.Background(), []Finding{{Kind: "unknown", ID: "u4", At: now}})
	decs5, _ := eng.RunRound(context.Background(), []Finding{{Kind: "unknown", ID: "u5", At: now}})
	if len(decs5) != 1 || decs5[0].ByRule != "model-stub" {
		t.Errorf("after cooldown judge should be used: %+v", decs5)
	}
	if st.Data.ModelFailStreak != 0 {
		t.Errorf("streak should reset on success")
	}
}

func TestJudgeNilAndShortDecisions(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st, audit := newStore(t, now)
	eng := NewEngine(Config{}, nil, nil, &AuditEscalator{Store: st, Audit: audit}, st, audit)
	decs, err := eng.RunRound(context.Background(), []Finding{{Kind: "unknown", ID: "u1", At: now}})
	if err != nil {
		t.Fatal(err)
	}
	if len(decs) != 1 || decs[0].ByRule != "degraded" {
		t.Errorf("nil judge should degrade: %+v", decs)
	}

	st2, audit2 := newStore(t, now)
	judge := &StubJudge{Decisions: []Decision{}}
	eng2 := NewEngine(Config{}, nil, judge, &AuditEscalator{Store: st2, Audit: audit2}, st2, audit2)
	decs2, _ := eng2.RunRound(context.Background(), []Finding{{Kind: "unknown", ID: "u2", At: now}, {Kind: "unknown", ID: "u3", At: now}})
	if len(decs2) != 2 || decs2[0].ByRule != "model" || decs2[1].Op != "snooze" {
		t.Errorf("short judge decisions should auto-snooze: %+v", decs2)
	}
}

func TestEngineErrorsAndReject(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	// nil store
	eng := NewEngine(Config{}, nil, nil, nil, nil, nil)
	if _, err := eng.RunRound(context.Background(), nil); err == nil {
		t.Error("nil store must error")
	}
	st, audit := newStore(t, now)
	eng2 := NewEngine(Config{}, nil, &StubJudge{}, &AuditEscalator{Store: st, Audit: audit}, st, audit)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := eng2.RunRound(ctx, nil); err == nil {
		t.Error("canceled ctx must error")
	}
	// reject without reason errors
	badReject := ruleFunc(func(f Finding, s *state.Store) (Decision, bool) {
		return Decision{Op: "reject"}, true
	})
	eng3 := NewEngine(Config{}, []Rule{badReject}, nil, nil, st, audit)
	if _, err := eng3.RunRound(context.Background(), []Finding{{Kind: "imp", ID: "z"}}); err == nil {
		t.Error("reject without reason must error")
	}
	// duplicate imp marked seen after reject
	st.MarkSeen("imp-1")
	eng4 := NewEngine(Config{}, nil, &StubJudge{}, &AuditEscalator{Store: st, Audit: audit}, st, audit)
	decs, err := eng4.RunRound(context.Background(), []Finding{{Kind: "imp", ID: "imp-1"}})
	if err != nil || len(decs) != 1 || decs[0].Op != "reject" {
		t.Errorf("duplicate reject: %+v %v", decs, err)
	}
}

func TestEscalatorWithoutAudit(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st, _ := newStore(t, now)
	esc := &AuditEscalator{Store: st} // nil audit is fine
	if err := esc.Escalate(Finding{Kind: "overload", ID: "1"}, Decision{Op: "escalate", Reason: "r"}, 1); err != nil {
		t.Fatal(err)
	}
	if !st.IsSnoozed("overload:1") {
		t.Error("snooze not stored")
	}
}

func TestStubJudgeDefault(t *testing.T) {
	j := &StubJudge{}
	decs, err := j.Judge(context.Background(), []Finding{{Kind: "unknown", ID: "a"}})
	if err != nil || len(decs) != 1 || decs[0].Op != "snooze" || decs[0].SnoozeH != 12 || decs[0].FindingID != "a" {
		t.Errorf("stub judge default = %+v %v", decs, err)
	}
	if j.Calls != 1 {
		t.Errorf("calls = %d", j.Calls)
	}
}

func TestDuplicateImpMarkedSeenAfterDecision(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cur := now
	st, err := state.Open(t.TempDir(), func() time.Time { return cur })
	if err != nil {
		t.Fatal(err)
	}
	audit, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(Config{}, nil, &StubJudge{}, &AuditEscalator{Store: st, Audit: audit}, st, audit)
	f := []Finding{{Kind: "imp", ID: "imp-77", At: now}}
	decs, err := eng.RunRound(context.Background(), f)
	if err != nil || len(decs) != 1 || decs[0].Op != "snooze" {
		t.Fatalf("first round = %+v err=%v", decs, err)
	}
	if !st.SeenBefore("imp-77") {
		t.Fatalf("an imp finding must be marked seen after receiving a decision")
	}
	cur = now.Add(13 * time.Hour) // the 12h snooze expires
	decs2, err := eng.RunRound(context.Background(), []Finding{{Kind: "imp", ID: "imp-77", At: cur}})
	if err != nil || len(decs2) != 1 || decs2[0].Op != "reject" || decs2[0].ByRule != RuleDuplicate {
		t.Fatalf("second occurrence should hit duplicate_reject: %+v err=%v", decs2, err)
	}
}

func TestApplyDecisions(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st, audit := newStore(t, now)
	q, err := queue.Open(t.TempDir(), func() time.Time { return now }, audit)
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	tkText := "---\ntitle: 失败样本\nrepo: " + repo + "\ntest_cmd: true\nscope: README.md\npriority: 1\nteam: off\nscale: S\ncreated: 2026-12-24\n---\n\n## 需求描述\n修复。\n\n## 验收标准\n- [ ] 通过\n\n### 不做\n- 不改 A\n- 不改 B\n"
	if err := os.WriteFile(filepath.Join(q.Root, "failed", "2026-12-24-slug-1.md"), []byte(tkText), 0o644); err != nil {
		t.Fatal(err)
	}
	findings := []Finding{{Kind: "timeout", ID: "slug-1", At: now}}
	decs := []Decision{{Op: "requeue", ByRule: RuleTimeout, FindingID: "slug-1"}, {Op: "escalate", SnoozeH: 12, ByRule: RuleOverload, FindingID: "slug-1"}}
	applied, err := Apply(context.Background(), ActionDeps{Queue: q, Store: st, Audit: audit}, findings, decs)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 2 || applied[0].Result != "ok" {
		t.Errorf("applied = %+v", applied)
	}
	if _, err := os.Stat(filepath.Join(q.Root, "pending", "2026-12-24-slug-1.md")); err != nil {
		t.Errorf("requeue action did not move ticket: %v", err)
	}
	recs, _ := audit.Records()
	found := false
	for _, r := range recs {
		if r.Event == "triage_applied" {
			found = true
		}
	}
	if !found {
		t.Errorf("triage_applied audit missing")
	}
}

func TestNotifyingEscalatorWritesOutbox(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st, audit := newStore(t, now)
	ob, err := notify.Open(filepath.Join(t.TempDir(), "outbox"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	esc := &NotifyingEscalator{Inner: &AuditEscalator{Store: st, Audit: audit}, Outbox: ob}
	if err := esc.Escalate(Finding{Kind: "overload", ID: "o1"}, Decision{Op: "escalate", Reason: "human needed"}, 12); err != nil {
		t.Fatal(err)
	}
	if !st.IsSnoozed("overload:o1") {
		t.Error("inner escalator should record snooze")
	}
	b, _ := os.ReadFile(filepath.Join(ob.Dir, "outbox.jsonl"))
	if !strings.Contains(string(b), "overload/o1") || !strings.Contains(string(b), "human needed") {
		t.Errorf("outbox content = %q", b)
	}
}

func TestNotifyingEscalatorOutboxFailureIsNonFatal(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	st, audit := newStore(t, now)
	// Deterministic Notify failure: the outbox "directory" is an existing
	// regular file, so OpenFile(<file>/outbox.jsonl) errors with ENOTDIR.
	notADir := filepath.Join(t.TempDir(), "occupier")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ob := &notify.Outbox{Dir: notADir, Clock: func() time.Time { return now }}
	esc := &NotifyingEscalator{
		Inner:  &AuditEscalator{Store: st, Audit: audit},
		Outbox: ob,
		Audit:  audit,
		Now:    func() time.Time { return now },
	}
	if err := esc.Escalate(Finding{Kind: "overload", ID: "o9"}, Decision{Op: "escalate", Reason: "human needed"}, 12); err != nil {
		t.Fatalf("outbox failure must not abort the round: %v", err)
	}
	if !st.IsSnoozed("overload:o9") {
		t.Error("inner escalator should still record the snooze")
	}
	recs, _ := audit.Records()
	found := false
	for _, r := range recs {
		if r.Event == "notify_failed" {
			found = true
		}
	}
	if !found {
		t.Errorf("notify_failed audit record missing")
	}
	if err := audit.Verify(); err != nil {
		t.Fatalf("audit chain broke: %v", err)
	}
}
