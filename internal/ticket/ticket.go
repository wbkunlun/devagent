// Package ticket defines the task-ticket contract: a markdown file with YAML
// frontmatter plus a body. Parse turns a file into a Ticket; Validate returns
// the list of rule violations (ERROR blocks enqueueing, WARN is advisory).
package ticket

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Severity classifies a validation issue.
type Severity string

const (
	SeverityError Severity = "ERROR"
	SeverityWarn  Severity = "WARN"
)

// Issue is one rule violation.
type Issue struct {
	Severity Severity
	Rule     string
	Line     int
	Msg      string
}

func (i Issue) String() string {
	line := i.Line
	if line <= 0 {
		line = 1
	}
	return fmt.Sprintf("%s [%s] %s", i.Severity, i.Rule, i.Msg)
}

// Ticket is the parsed task contract.
type Ticket struct {
	Slug       string // filename core without date prefix, e.g. simple-fix
	Title      string
	Repo       string
	DPMS       string
	TestCmd    string
	Scope      []string
	Priority   int
	Team       string // off | full (default off)
	Scale      string // S | M | L | XL (default M)
	TimeoutMin int    // overrides the scale default when > 0
	Created    time.Time
	Acceptance []string
	NotDo      []string
	Raw        []byte
	FilePath   string

	acceptanceHeading bool
	body              string
}

type stringList []string

func (s *stringList) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		raw := strings.TrimSpace(value.Value)
		if raw == "" {
			*s = nil
			return nil
		}
		for _, p := range strings.Split(raw, ",") {
			if p = strings.TrimSpace(p); p != "" {
				*s = append(*s, p)
			}
		}
		return nil
	case yaml.SequenceNode:
		var out []string
		if err := value.Decode(&out); err != nil {
			return err
		}
		for _, p := range out {
			if p = strings.TrimSpace(p); p != "" {
				*s = append(*s, p)
			}
		}
		return nil
	default:
		return errors.New("ticket: scope must be a list or a comma-separated string")
	}
}

type frontmatter struct {
	Title      string     `yaml:"title"`
	Repo       string     `yaml:"repo"`
	DPMS       string     `yaml:"dpms"`
	TestCmd    string     `yaml:"test_cmd"`
	Scope      stringList `yaml:"scope"`
	Priority   int        `yaml:"priority"`
	Team       string     `yaml:"team"`
	Scale      string     `yaml:"scale"`
	TimeoutMin int        `yaml:"timeout_min"`
	Created    string     `yaml:"created"`
}

// Parse reads and parses a ticket file. The slug is derived from the filename
// (a leading YYYY-MM-DD- is stripped).
func Parse(path string) (*Ticket, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	t, err := ParseBytes(raw)
	if err != nil {
		return nil, err
	}
	t.FilePath = path
	t.Slug = SlugFromFilename(filepath.Base(path))
	return t, nil
}

// ParseBytes parses ticket content (used by tests and in-memory flows).
func ParseBytes(raw []byte) (*Ticket, error) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil, errors.New("ticket: missing YAML frontmatter (first line must be ---)")
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return nil, errors.New("ticket: unterminated YAML frontmatter")
	}
	var fm frontmatter
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &fm); err != nil {
		return nil, fmt.Errorf("ticket: frontmatter: %w", err)
	}
	t := &Ticket{
		Title:      strings.TrimSpace(fm.Title),
		Repo:       strings.TrimSpace(fm.Repo),
		DPMS:       strings.TrimSpace(fm.DPMS),
		TestCmd:    strings.TrimSpace(fm.TestCmd),
		Scope:      []string(fm.Scope),
		Priority:   fm.Priority,
		Team:       strings.TrimSpace(fm.Team),
		Scale:      strings.TrimSpace(fm.Scale),
		TimeoutMin: fm.TimeoutMin,
		Raw:        append([]byte(nil), raw...),
	}
	if t.Team == "" {
		t.Team = "off"
	}
	if t.Scale == "" {
		t.Scale = "M"
	}
	if s := strings.TrimSpace(fm.Created); s != "" {
		if d, err := time.Parse("2006-01-02", s); err == nil {
			t.Created = d
		}
	}

	// Body: sections 验收标准 and 不做 (markdown code fences are opaque).
	bodyLines := lines[end+1:]
	var bodyBuf []string
	section := ""
	inFence := false
	for _, ln := range bodyLines {
		bodyBuf = append(bodyBuf, ln)
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := headingRe.FindStringSubmatch(trimmed); m != nil {
			level := len(m[1])
			heading := strings.TrimSpace(m[2])
			section = heading
			if heading == "验收标准" && level == 2 {
				t.acceptanceHeading = true
			}
			continue
		}
		switch section {
		case "验收标准":
			if item, ok := parseCheckbox(trimmed); ok {
				t.Acceptance = append(t.Acceptance, item)
			}
		case "不做":
			if item, ok := parseBullet(trimmed); ok {
				t.NotDo = append(t.NotDo, item)
			}
		}
	}
	t.body = strings.Join(bodyBuf, "\n")
	return t, nil
}

// SlugFromFilename derives a ticket slug from a file name: strip the extension
// and a leading YYYY-MM-DD- date prefix.
func SlugFromFilename(name string) string {
	base := strings.TrimSuffix(name, filepath.Ext(name))
	re := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-(.+)$`)
	if m := re.FindStringSubmatch(base); len(m) == 2 {
		return m[1]
	}
	return base
}

func parseCheckbox(line string) (string, bool) {
	for _, p := range []string{"- [ ] ", "- [x] ", "- [X] ", "* [ ] ", "* [x] ", "* [X] ", "- [ ]\t", "* [ ]\t"} {
		if strings.HasPrefix(line, p) {
			return strings.TrimSpace(strings.TrimPrefix(line, p)), true
		}
	}
	if line == "- [ ]" || line == "- [x]" || line == "- [X]" {
		return "", true
	}
	return "", false
}

func parseBullet(line string) (string, bool) {
	if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
		if _, isBox := parseCheckbox(line); isBox {
			return "", false
		}
		return strings.TrimSpace(line[2:]), true
	}
	return "", false
}

var (
	dpmsRe       = regexp.MustCompile(`^(\d+(,\d+)*|auto|none)$`)
	headingRe    = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	echoRCRe     = regexp.MustCompile(`echo[^\n]*\$\?`)
	syntaxOnlyRe = regexp.MustCompile(`(^|\s)(zsh|bash)\s+-n\s|py_compile|--dry-run`)
	openScopeRe  = regexp.MustCompile(`自行判断|找重构点|全面巡检|你看着办|自由发挥`)
	placeholders = []string{"<动词开头", "<可验证的条件", "<需求id", "<repo>"}
	nonDestruct  = []string{"worktree add", "--detach", "stash show", "git show"}
)

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// HasErrors reports whether any issue is an ERROR.
func HasErrors(issues []Issue) bool {
	for _, is := range issues {
		if is.Severity == SeverityError {
			return true
		}
	}
	return false
}

// Split partitions issues into errors and warnings.
func Split(issues []Issue) (errs, warns []Issue) {
	for _, is := range issues {
		if is.Severity == SeverityError {
			errs = append(errs, is)
		} else {
			warns = append(warns, is)
		}
	}
	return errs, warns
}

func (t *Ticket) lineOf(substr string) int {
	lines := strings.Split(string(t.Raw), "\n")
	for i, ln := range lines {
		if strings.Contains(ln, substr) {
			return i + 1
		}
	}
	return 1
}

// Validate checks every rule and returns issues in a deterministic order.
// Rules are table-driven in spirit: each rule has a stable ID for tests/lint.
func (t *Ticket) Validate() []Issue {
	var out []Issue
	errAt := func(rule string, line int, msg string, args ...any) {
		out = append(out, Issue{Severity: SeverityError, Rule: rule, Line: line, Msg: fmt.Sprintf(msg, args...)})
	}
	warnAt := func(rule string, line int, msg string, args ...any) {
		out = append(out, Issue{Severity: SeverityWarn, Rule: rule, Line: line, Msg: fmt.Sprintf(msg, args...)})
	}

	if t.Slug == "" {
		errAt("slug.empty", 1, "slug is empty (derive it from the filename)")
	}
	if strings.TrimSpace(t.Title) == "" {
		errAt("required.title", 1, "title is required")
	} else if n := runeLen(t.Title); n > 30 {
		warnAt("title.length", 1, "title is longer than 30 characters (%d)", n)
	}
	if strings.TrimSpace(t.Repo) == "" {
		errAt("required.repo", 1, "repo is required")
	} else if info, err := os.Stat(t.Repo); err != nil {
		errAt("repo.exists", 1, "repo path does not exist: %s", t.Repo)
	} else if info.IsDir() {
		if _, err := os.Stat(filepath.Join(t.Repo, ".git")); err != nil {
			errAt("repo.git", 1, "repo is not a git repository: %s", t.Repo)
		}
	} else {
		errAt("repo.exists", 1, "repo path is not a directory: %s", t.Repo)
	}
	if strings.TrimSpace(t.DPMS) == "" {
		errAt("required.dpms", 1, "dpms is required (id | auto | none)")
	} else if !dpmsRe.MatchString(t.DPMS) {
		errAt("dpms.value", 1, "dpms must be numeric ids, auto, or none (got %q)", t.DPMS)
	}
	if strings.TrimSpace(t.TestCmd) == "" {
		errAt("required.test_cmd", 1, "test_cmd is required")
	} else {
		if echoRCRe.MatchString(t.TestCmd) {
			errAt("testcmd.echo_rc", 1, "test_cmd must not end with '; echo rc=$?' — echo always succeeds and masks the real rc")
		}
		if syntaxOnlyRe.MatchString(t.TestCmd) {
			warnAt("testcmd.syntax_only", 1, "test_cmd looks like a syntax-only gate; acceptance should have a behavioural criterion")
		}
	}
	if len(t.Scope) == 0 {
		errAt("required.scope", 1, "scope is required (relative change-path whitelist)")
	}
	for _, s := range t.Scope {
		if filepath.IsAbs(s) || strings.HasPrefix(s, "..") || strings.HasPrefix(s, "/") {
			errAt("scope.relative", 1, "scope entries must be relative paths: %s", s)
		}
	}
	if t.Priority <= 0 {
		errAt("required.priority", 1, "priority is required (positive integer; smaller runs first)")
	}
	if t.Created.IsZero() {
		errAt("required.created", 1, "created is required (YYYY-MM-DD)")
	}
	if t.Team != "off" && t.Team != "full" {
		errAt("team.value", 1, "team must be off or full (got %q)", t.Team)
	}
	switch t.Scale {
	case "S", "M", "L", "XL":
	default:
		errAt("scale.value", 1, "scale must be S, M, L or XL (got %q)", t.Scale)
	}
	if t.TimeoutMin < 0 {
		errAt("timeout.invalid", 1, "timeout_min must be >= 0")
	}

	if !t.acceptanceHeading {
		errAt("acceptance.heading", 1, "missing exact '## 验收标准' heading")
	} else if len(t.Acceptance) == 0 {
		errAt("acceptance.empty", 1, "no '- [ ]' checkbox under '## 验收标准'")
	}
	if len(t.NotDo) < 2 {
		errAt("notdo.count", 1, "need at least 2 items under '### 不做' (got %d)", len(t.NotDo))
	}

	for _, ph := range placeholders {
		if strings.Contains(string(t.Raw), ph) {
			errAt("placeholder.residual", t.lineOf(ph), "template placeholder left in ticket: %s…", ph)
		}
	}

	hay := t.Title + "\n" + t.body
	if loc := openScopeRe.FindString(hay); loc != "" {
		if t.Team != "off" {
			errAt("open_scope.team_full", 1, "open-scope wording (%q) requires team: off or a narrowed ticket", loc)
		} else {
			warnAt("open_scope.team_off", 1, "open-scope wording (%q) with team: off — consider narrowing", loc)
		}
	}

	if strings.Contains(t.body, "git stash") || strings.Contains(t.body, "stash@{") {
		found := false
		for _, nd := range nonDestruct {
			if strings.Contains(t.body, nd) {
				found = true
				break
			}
		}
		if !found {
			errAt("stash.conflict", 1, "body mentions stash but gives no non-destructive verification path (worktree add --detach / stash show / git show)")
		}
	}
	return out
}
