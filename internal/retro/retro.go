// Package retro is the improvement ledger.
//
// Every review finding is recorded here. Status machine: open → accepted /
// rejected. Two mechanisms make this more than a log:
//
//   - Reject requires file:line-shaped evidence (evidence-based rejection).
//   - Recurrences: when the same finding class appears for the second time,
//     a "gate candidate" item is created automatically — "错两次写成检查器"
//     (the second recurrence should become a checker/gate, not another prose
//     rule).
package retro

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/wbkunlun/devagent/internal/ticket"
	"gopkg.in/yaml.v3"
)

// Status values.
const (
	StatusOpen     = "open"
	StatusAccepted = "accepted"
	StatusRejected = "rejected"
)

// KindGateCandidate marks the auto-generated "write a checker" item.
const KindGateCandidate = "gate-candidate"

// Item is one improvement-ledger entry.
type Item struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Kind          string `json:"kind"`
	Status        string `json:"status"`
	Evidence      string `json:"evidence,omitempty"`
	Recurrences   int    `json:"recurrences"`
	GateCandidate bool   `json:"gate_candidate,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

var evidenceRe = regexp.MustCompile(`[A-Za-z0-9_./\-]+\.[A-Za-z0-9]+:\d+`)

// Reject moves the item to rejected; reason must cite file:line evidence.
func (i *Item) Reject(reason string) error {
	if !evidenceRe.MatchString(reason) {
		return errors.New("retro: reject requires file:line evidence in the reason")
	}
	i.Status = StatusRejected
	i.Reason = strings.TrimSpace(reason)
	return nil
}

// Accept marks the item accepted.
func (i *Item) Accept() { i.Status = StatusAccepted }

// Finding is the review-side input to the ledger (decoupled from review pkg).
type Finding struct {
	Kind       string
	Issue      string
	Loc        string
	Severity   string
	Suggestion string
}

// Ledger persists items in a JSON file (tmp + rename + 0600).
type Ledger struct {
	path  string
	now   func() time.Time
	Items []Item
}

type ledgerFile struct {
	Items []Item `json:"items"`
}

// Open loads or initializes a ledger at path.
func Open(path string, now func() time.Time) (*Ledger, error) {
	if path == "" {
		return nil, errors.New("retro: empty path")
	}
	if now == nil {
		return nil, errors.New("retro: nil clock")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	l := &Ledger{path: path, now: now}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return l, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(b)) != "" {
		var f ledgerFile
		if err := json.Unmarshal(b, &f); err != nil {
			return nil, fmt.Errorf("retro: parse %s: %w", path, err)
		}
		l.Items = f.Items
	}
	return l, nil
}

// Path returns the ledger file path.
func (l *Ledger) Path() string { return l.path }

// Save atomically persists the ledger (0600).
func (l *Ledger) Save() error {
	b, err := json.MarshalIndent(ledgerFile{Items: l.Items}, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.path)
}

var fileTokenRe = regexp.MustCompile(`[A-Za-z0-9_./\-]+\.[A-Za-z0-9]+`)

func normalize(s string) string {
	// Concrete file tokens are evidence, not identity: "outside scope: a.txt"
	// and "outside scope: b.txt" are the same defect class for recurrence.
	s = fileTokenRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "<file>")
	var b strings.Builder
	prevSpace := false
	for _, r := range strings.TrimSpace(strings.ToLower(s)) {
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
			}
			prevSpace = true
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	out := b.String()
	if runes := []rune(out); len(runes) > 80 {
		out = string(runes[:80])
	}
	return out
}

func (l *Ledger) nextID() string {
	max := 0
	for _, it := range l.Items {
		var n int
		if _, err := fmt.Sscanf(it.ID, "IMP-%04d", &n); err == nil && n > max {
			max = n
		}
	}
	return fmt.Sprintf("IMP-%04d", max+1)
}

// Record adds a finding to the ledger. If the same finding class (kind +
// normalized issue) already exists, its Recurrences is incremented; when it
// reaches 2 a gate-candidate item is created automatically.
func (l *Ledger) Record(f Finding) (Item, error) {
	kind := strings.TrimSpace(f.Kind)
	if kind == "" {
		kind = "review"
	}
	norm := normalize(f.Issue)
	ev := strings.TrimSpace(f.Loc)
	if ev == "" {
		ev = "review:1"
	}
	for i := range l.Items {
		it := &l.Items[i]
		if it.Kind == kind && normalize(it.Title) == norm {
			it.Recurrences++
			if it.Recurrences >= 2 && !it.GateCandidate {
				it.GateCandidate = true
				if it.Status == StatusOpen {
					it.Status = StatusOpen
				}
				it.Reason = "同类 finding 第 2 次出现 → 写成检查器/门禁（人工裁决后实施）"
				cand := Item{
					ID:            l.nextID(),
					Title:         "门禁候选: " + it.Title,
					Kind:          KindGateCandidate,
					Status:        StatusOpen,
					Evidence:      ev,
					Recurrences:   1,
					GateCandidate: true,
					Reason:        "错两次写成检查器：源 IMP " + it.ID,
				}
				l.Items = append(l.Items, cand)
			}
			return *it, nil
		}
	}
	item := Item{
		ID:          l.nextID(),
		Title:       strings.TrimSpace(f.Issue),
		Kind:        kind,
		Status:      StatusOpen,
		Evidence:    ev,
		Recurrences: 1,
	}
	l.Items = append(l.Items, item)
	return item, nil
}

// Get returns the item with the given id.
func (l *Ledger) Get(id string) (*Item, bool) {
	for i := range l.Items {
		if l.Items[i].ID == id {
			return &l.Items[i], true
		}
	}
	return nil, false
}

// Accept marks an item accepted.
func (l *Ledger) Accept(id string) error {
	it, ok := l.Get(id)
	if !ok {
		return fmt.Errorf("retro: unknown item %s", id)
	}
	it.Accept()
	return nil
}

// Reject marks an item rejected with evidence-carrying reason.
func (l *Ledger) Reject(id, reason string) error {
	it, ok := l.Get(id)
	if !ok {
		return fmt.Errorf("retro: unknown item %s", id)
	}
	return it.Reject(reason)
}

// GateCandidates returns all gate-candidate items.
func (l *Ledger) GateCandidates() []Item {
	var out []Item
	for _, it := range l.Items {
		if it.Kind == KindGateCandidate {
			out = append(out, it)
		}
	}
	return out
}

// Batch turns accepted items into one implementation ticket. The caller owns
// filling Repo/Scope before linting (Batch is a planning helper).
func Batch(items []Item) *ticket.Ticket {
	var acc []Item
	for _, it := range items {
		if it.Status == StatusAccepted {
			acc = append(acc, it)
		}
	}
	acceptance := make([]string, 0, len(acc))
	var raw strings.Builder
	raw.WriteString("## 需求描述\n批量实施已接受的改进项。\n\n## 验收标准\n")
	for _, it := range acc {
		acceptance = append(acceptance, fmt.Sprintf("%s %s（%s）", it.ID, it.Title, it.Evidence))
		raw.WriteString("- [ ] " + it.ID + " " + it.Title + "\n")
	}
	raw.WriteString("\n### 不做\n- 不改无关代码\n- 不改无关测试\n")
	return &ticket.Ticket{
		Slug:       "imp-batch",
		Title:      fmt.Sprintf("批量实施改进项（%d 项）", len(acc)),
		Acceptance: acceptance,
		NotDo:      []string{"不改无关代码", "不改无关测试"},
		Raw:        []byte(raw.String()),
	}
}

// batchFrontmatter is the YAML frontmatter of a written batch ticket.
// Marshaling through yaml.v3 keeps values escaped: a test_cmd like
// `echo #hi` must not silently truncate at the `#` (comment).
type batchFrontmatter struct {
	Title    string   `yaml:"title"`
	Repo     string   `yaml:"repo"`
	TestCmd  string   `yaml:"test_cmd"`
	Scope    []string `yaml:"scope"`
	Priority int      `yaml:"priority"`
	Team     string   `yaml:"team"`
	Scale    string   `yaml:"scale"`
	Created  string   `yaml:"created"`
}

// WritePendingBatch renders all accepted ledger items into one batch ticket
// under <queueRoot>/pending/<YYYY-MM-DD>-imp-batch.md using the atomic
// tmp+rename convention, and returns the ticket path.
func (l *Ledger) WritePendingBatch(queueRoot, repo, testCmd string, scope []string, priority int, created time.Time) (string, error) {
	if strings.TrimSpace(queueRoot) == "" {
		return "", errors.New("retro: batch requires a queue-root")
	}
	if strings.TrimSpace(repo) == "" {
		return "", errors.New("retro: batch requires a repo")
	}
	// Existence-only, consistent with ticket.Validate: a worktree/submodule
	// has .git as a plain file and is still a valid git repo.
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		return "", errors.New("retro: batch requires a git repo (missing .git)")
	}
	if strings.TrimSpace(testCmd) == "" {
		return "", errors.New("retro: batch requires a test_cmd")
	}
	if len(scope) == 0 {
		return "", errors.New("retro: batch requires a scope")
	}
	if priority <= 0 {
		// Spec default: an explicit 0 (unset) from the caller gets 5 by design.
		priority = 5
	}
	accepted := 0
	for _, it := range l.Items {
		if it.Status == StatusAccepted {
			accepted++
		}
	}
	if accepted == 0 {
		return "", errors.New("retro: no accepted items to batch")
	}
	tk := Batch(l.Items)
	tk.Repo = repo
	tk.TestCmd = testCmd
	tk.Scope = scope
	tk.Priority = priority
	tk.Team = "off"
	tk.Scale = "M"
	tk.Created = created

	day := created.Format("2006-01-02")
	dir := filepath.Join(queueRoot, "pending")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, day+"-imp-batch.md")
	fmBytes, err := yaml.Marshal(batchFrontmatter{
		Title:    tk.Title,
		Repo:     tk.Repo,
		TestCmd:  tk.TestCmd,
		Scope:    tk.Scope,
		Priority: tk.Priority,
		Team:     tk.Team,
		Scale:    tk.Scale,
		Created:  day,
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.Write(fmBytes)
	b.WriteString("---\n\n")
	b.Write(tk.Raw)
	tmp := path + ".tmp"
	defer func() { _ = os.Remove(tmp) }()
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	return path, nil
}
