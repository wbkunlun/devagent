// Package state provides devagent's two persistence primitives:
//
//   - Store: a small atomic JSON store (tmp + rename + chmod 0600) holding
//     snooze entries, model cooldown counters and similar operator state.
//   - Audit: an append-only JSONL event log with a SHA-256 hash chain so that
//     tampering is detectable via Verify.
package state

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ---------- Store ----------

// SnoozeEntry suppresses repeated handling of the same item until Until.
type SnoozeEntry struct {
	Until  time.Time `json:"until"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at,omitempty"`
}

// Data is the persisted operator state.
type Data struct {
	Snooze          map[string]SnoozeEntry `json:"snooze"`
	Seen            map[string]bool        `json:"seen,omitempty"`
	ModelFailStreak int                    `json:"model_fail_streak,omitempty"`
	ModelCooldown   int                    `json:"model_cooldown_rounds_left,omitempty"`
	LastEscalate    string                 `json:"last_escalate,omitempty"`
}

// Store is the JSON state store rooted at <dir>/state.json.
type Store struct {
	path string
	now  func() time.Time
	Data Data
}

// Open loads (or initializes) the store in dir. now is the injected clock.
func Open(dir string, now func() time.Time) (*Store, error) {
	if dir == "" {
		return nil, errors.New("state: empty dir")
	}
	if now == nil {
		return nil, errors.New("state: nil clock")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{
		path: filepath.Join(dir, "state.json"),
		now:  now,
		Data: Data{Snooze: map[string]SnoozeEntry{}, Seen: map[string]bool{}},
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(b)) != "" {
		if err := json.Unmarshal(b, &s.Data); err != nil {
			return nil, fmt.Errorf("state: parse %s: %w", s.path, err)
		}
	}
	if s.Data.Snooze == nil {
		s.Data.Snooze = map[string]SnoozeEntry{}
	}
	if s.Data.Seen == nil {
		s.Data.Seen = map[string]bool{}
	}
	return s, nil
}

// Path returns the state file path.
func (s *Store) Path() string { return s.path }

// Now returns the injected clock's current time.
func (s *Store) Now() time.Time { return s.now() }

// Save atomically writes the state with 0600 permissions.
func (s *Store) Save() error {
	b, err := json.MarshalIndent(s.Data, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// IsSnoozed reports whether key is currently snoozed.
func (s *Store) IsSnoozed(key string) bool {
	e, ok := s.Data.Snooze[key]
	return ok && e.Until.After(s.now())
}

// SetSnooze stores a snooze entry and persists the store.
func (s *Store) SetSnooze(key string, d time.Duration, reason string) error {
	if d <= 0 {
		return errors.New("state: snooze duration must be positive")
	}
	now := s.now()
	s.Data.Snooze[key] = SnoozeEntry{Until: now.Add(d), Reason: reason, At: now}
	return s.Save()
}

// Snooze returns the stored snooze entry for key.
func (s *Store) Snooze(key string) (SnoozeEntry, bool) {
	e, ok := s.Data.Snooze[key]
	return e, ok
}

// MarkSeen records an id as handled.
func (s *Store) MarkSeen(id string) { s.Data.Seen[id] = true }

// SeenBefore reports whether id was already handled.
func (s *Store) SeenBefore(id string) bool { return s.Data.Seen[id] }

// RecordModelFail increments the consecutive model-failure counter.
func (s *Store) RecordModelFail() { s.Data.ModelFailStreak++ }

// ResetModelFail clears the model-failure streak after a successful call.
func (s *Store) ResetModelFail() { s.Data.ModelFailStreak = 0 }

// EnterCooldown disables model judging for the given number of rounds.
func (s *Store) EnterCooldown(rounds int) {
	s.Data.ModelCooldown = rounds
	s.Data.ModelFailStreak = 0
}

// InCooldown reports whether the model is cooling down.
func (s *Store) InCooldown() bool { return s.Data.ModelCooldown > 0 }

// DecCooldown decrements the cooldown counter by one round.
func (s *Store) DecCooldown() {
	if s.Data.ModelCooldown > 0 {
		s.Data.ModelCooldown--
	}
}

// ---------- Audit ----------

// Record is one line of the audit chain.
type Record struct {
	Seq   int            `json:"seq"`
	Ts    string         `json:"ts"`
	Event string         `json:"event"`
	Data  map[string]any `json:"data,omitempty"`
	Prev  string         `json:"prev"`
	Hash  string         `json:"hash"`
}

// Audit is an append-only JSONL event log with a SHA-256 hash chain.
type Audit struct {
	Dir  string
	File string
	seq  int
	tail string
}

// OpenAudit opens (or creates) the audit directory and reads the chain tail.
func OpenAudit(dir string) (*Audit, error) {
	if dir == "" {
		return nil, errors.New("state: empty audit dir")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	a := &Audit{Dir: dir, File: filepath.Join(dir, "audit.jsonl")}
	recs, err := a.Records()
	if err != nil {
		return nil, err
	}
	if n := len(recs); n > 0 {
		a.seq = recs[n-1].Seq
		a.tail = recs[n-1].Hash
	}
	return a, nil
}

// Path returns the audit file path.
func (a *Audit) Path() string { return a.File }

func auditDigest(prev string, r Record) string {
	payload := struct {
		Seq   int            `json:"seq"`
		Ts    string         `json:"ts"`
		Event string         `json:"event"`
		Data  map[string]any `json:"data,omitempty"`
		Prev  string         `json:"prev"`
	}{r.Seq, r.Ts, r.Event, r.Data, prev}
	b, _ := json.Marshal(payload)
	h := sha256.New()
	h.Write([]byte(prev))
	h.Write([]byte("\n"))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

// Append writes a new event. ts is formatted in UTC (deterministic).
//
// The append is serialized across processes with an exclusive flock on the
// audit file itself and the chain tail is re-read under the lock, so two
// concurrent writers (e.g. run + triage) can never fork the hash chain.
func (a *Audit) Append(ev string, data map[string]any, ts time.Time) (Record, error) {
	if a == nil {
		return Record{}, errors.New("state: nil audit")
	}
	f, err := os.OpenFile(a.File, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return Record{}, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return Record{}, err
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()

	seq, tail := a.seq, a.tail
	if b, rerr := os.ReadFile(a.File); rerr == nil {
		if trimmed := bytes.TrimRight(b, "\n"); len(trimmed) > 0 {
			lines := bytes.Split(trimmed, []byte("\n"))
			var last Record
			if json.Unmarshal(lines[len(lines)-1], &last) == nil {
				seq, tail = last.Seq, last.Hash
			}
		}
	}
	rec := Record{Seq: seq + 1, Ts: ts.UTC().Format(time.RFC3339), Event: ev, Data: data, Prev: tail}
	rec.Hash = auditDigest(rec.Prev, rec)
	b, err := json.Marshal(rec)
	if err != nil {
		return Record{}, err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return Record{}, err
	}
	a.seq = rec.Seq
	a.tail = rec.Hash
	return rec, nil
}

// Records reads all records from the audit file (missing file = empty chain).
func (a *Audit) Records() ([]Record, error) {
	b, err := os.ReadFile(a.File)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Record
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("audit: line %d: %w", len(out)+1, err)
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

// Verify recomputes the whole hash chain and reports the first inconsistency.
func (a *Audit) Verify() error {
	recs, err := a.Records()
	if err != nil {
		return err
	}
	prev := ""
	for i, r := range recs {
		if r.Seq != i+1 {
			return fmt.Errorf("audit: seq mismatch at line %d (got %d)", i+1, r.Seq)
		}
		if r.Prev != prev {
			return fmt.Errorf("audit: prev mismatch at seq %d", r.Seq)
		}
		if want := auditDigest(r.Prev, r); want != r.Hash {
			return fmt.Errorf("audit: hash mismatch at seq %d", r.Seq)
		}
		prev = r.Hash
	}
	return nil
}
