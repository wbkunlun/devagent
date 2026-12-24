package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	clk := func() time.Time { return now }
	s, err := Open(dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	if s.Path() == "" || !s.Now().Equal(now) {
		t.Fatalf("bad store basics")
	}
	if s.IsSnoozed("k") {
		t.Fatalf("fresh store must not be snoozed")
	}
	if err := s.SetSnooze("timeout:1", 2*time.Hour, "wait"); err != nil {
		t.Fatal(err)
	}
	if !s.IsSnoozed("timeout:1") {
		t.Fatalf("expected snoozed")
	}
	if e, ok := s.Snooze("timeout:1"); !ok || e.Reason != "wait" {
		t.Fatalf("bad snooze entry: %+v %v", e, ok)
	}
	if _, ok := s.Snooze("missing"); ok {
		t.Fatalf("missing key should not exist")
	}
	info, err := os.Stat(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("state file mode = %o, want 600", info.Mode().Perm())
	}
	s.MarkSeen("imp-1")
	s.RecordModelFail()
	s.RecordModelFail()
	if s.Data.ModelFailStreak != 2 {
		t.Errorf("streak = %d", s.Data.ModelFailStreak)
	}
	s.ResetModelFail()
	s.EnterCooldown(3)
	if s.Data.ModelFailStreak != 0 || !s.InCooldown() {
		t.Errorf("cooldown enter failed")
	}
	s.DecCooldown()
	if s.Data.ModelCooldown != 2 {
		t.Errorf("cooldown dec failed: %d", s.Data.ModelCooldown)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	// Reload: data persists.
	s2, err := Open(dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	if !s2.IsSnoozed("timeout:1") || !s2.SeenBefore("imp-1") || s2.Data.ModelCooldown != 2 {
		t.Errorf("reload lost data: %+v", s2.Data)
	}
	// Expire the snooze.
	now = now.Add(3 * time.Hour)
	if s2.IsSnoozed("timeout:1") {
		t.Errorf("snooze should have expired")
	}
}

func TestStoreErrors(t *testing.T) {
	if _, err := Open("", func() time.Time { return time.Time{} }); err == nil {
		t.Error("empty dir must error")
	}
	if _, err := Open(t.TempDir(), nil); err == nil {
		t.Error("nil clock must error")
	}
	s, _ := Open(t.TempDir(), func() time.Time { return time.Time{} })
	if err := s.SetSnooze("k", 0, "x"); err == nil {
		t.Error("zero duration must error")
	}
	// A corrupt state file must error on Open.
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte("{bad"), 0o600)
	if _, err := Open(dir, func() time.Time { return time.Time{} }); err == nil {
		t.Error("corrupt state should error")
	}
	// Empty state file is tolerated.
	dir2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir2, "state.json"), []byte("\n"), 0o600)
	if _, err := Open(dir2, func() time.Time { return time.Time{} }); err != nil {
		t.Errorf("blank state should open: %v", err)
	}
}

func TestAuditChain(t *testing.T) {
	dir := t.TempDir()
	a, err := OpenAudit(dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.Path() == "" {
		t.Fatal("empty audit path")
	}
	if err := a.Verify(); err != nil {
		t.Fatalf("empty chain should verify: %v", err)
	}
	ts := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	if _, err := a.Append("run_start", map[string]any{"caller": "test"}, ts); err != nil {
		t.Fatal(err)
	}
	r2, err := a.Append("claim", nil, ts.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if r2.Seq != 2 || r2.Event != "claim" || r2.Prev == "" || r2.Hash == "" {
		t.Errorf("unexpected record: %+v", r2)
	}
	if r2.Ts != "2026-12-24T12:01:00Z" {
		t.Errorf("ts format = %q", r2.Ts)
	}
	if err := a.Verify(); err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	recs, err := a.Records()
	if err != nil || len(recs) != 2 {
		t.Fatalf("records = %d err=%v", len(recs), err)
	}

	// Re-open continues the chain.
	a2, err := OpenAudit(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a2.Append("run_end", nil, ts.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := a2.Verify(); err != nil {
		t.Fatalf("reopened verify failed: %v", err)
	}

	// Tamper detection: flip a character in the first line.
	raw, _ := os.ReadFile(a.File)
	tampered := strings.Replace(string(raw), `"run_start"`, `"run_xstart"`, 1)
	if tampered == string(raw) {
		t.Fatal("test setup failed: no replacement")
	}
	if err := os.WriteFile(a.File, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a2.Verify(); err == nil {
		t.Errorf("tampered chain must fail Verify")
	}
}

func TestAuditErrors(t *testing.T) {
	if _, err := OpenAudit(""); err == nil {
		t.Error("empty dir must error")
	}
	var nilAudit *Audit
	if _, err := nilAudit.Append("x", nil, time.Time{}); err == nil {
		t.Error("nil audit append must error")
	}
	dir := t.TempDir()
	a, _ := OpenAudit(dir)
	// Corrupt line → Records error.
	_ = os.WriteFile(a.File, []byte("not json\n"), 0o600)
	if _, err := a.Records(); err == nil {
		t.Error("corrupt line must error")
	}
	// Gap in seq → Verify error.
	b, _ := OpenAudit(t.TempDir())
	_ = os.WriteFile(b.File, []byte(`{"seq":2,"ts":"x","event":"e","prev":"","hash":"h"}`+"\n"), 0o600)
	if err := b.Verify(); err == nil {
		t.Error("seq mismatch must be detected")
	}
	// Prev mismatch.
	_ = os.WriteFile(b.File, []byte(`{"seq":1,"ts":"x","event":"e","prev":"wrong","hash":"h"}`+"\n"), 0o600)
	if err := b.Verify(); err == nil {
		t.Error("prev mismatch must be detected")
	}
	// Hash mismatch with empty chain continuation.
	_ = os.WriteFile(b.File, []byte(`{"seq":1,"ts":"x","event":"e","prev":"","hash":"bad"}`+"\n"), 0o600)
	if err := b.Verify(); err == nil {
		t.Error("hash mismatch must be detected")
	}
}

func TestAuditConcurrentAppend(t *testing.T) {
	dir := t.TempDir()
	a1, err := OpenAudit(dir)
	if err != nil {
		t.Fatal(err)
	}
	a2, err := OpenAudit(dir)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if _, err := a1.Append("a1", map[string]any{"i": i}, ts); err != nil {
			t.Fatal(err)
		}
		if _, err := a2.Append("a2", map[string]any{"i": i}, ts); err != nil {
			t.Fatal(err)
		}
	}
	if err := a1.Verify(); err != nil {
		t.Fatalf("interleaved writers forked the audit chain: %v", err)
	}
	recs, err := a1.Records()
	if err != nil || len(recs) != 6 {
		t.Fatalf("records=%d err=%v", len(recs), err)
	}
	for i, r := range recs {
		if r.Seq != i+1 {
			t.Errorf("seq[%d] = %d", i, r.Seq)
		}
	}
}
