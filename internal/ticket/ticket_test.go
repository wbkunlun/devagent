package ticket

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mkRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func validText(repo string) string {
	return "---\n" +
		"title: 修复 README 拼写错误\n" +
		"repo: " + repo + "\n" +
		"dpms: none\n" +
		"test_cmd: grep -q \"the quick brown fox\" README.md && ! grep -q \"teh\" README.md\n" +
		"scope: README.md\n" +
		"priority: 2\n" +
		"team: off\n" +
		"scale: S\n" +
		"created: 2026-12-24\n" +
		"---\n" +
		"\n" +
		"## 需求描述\n把 README.md 里的 teh 改为 the。\n\n" +
		"## 证据\nREADME.md:3 含拼写错误。\n\n" +
		"## 验收标准\n- [ ] README.md 包含 the quick brown fox\n- [ ] README.md 不再包含 teh\n\n" +
		"### 不做\n- 不修改其他文件\n- 不改动仓库其他内容\n"
}

func parse(t *testing.T, repo, body string) *Ticket {
	t.Helper()
	tk, err := ParseBytes([]byte(body))
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	tk.Slug = "sample"
	return tk
}

func hasRule(issues []Issue, rule string, sev Severity) bool {
	for _, is := range issues {
		if is.Rule == rule && is.Severity == sev {
			return true
		}
	}
	return false
}

func TestValidTicketHasNoIssues(t *testing.T) {
	repo := mkRepo(t)
	tk := parse(t, repo, validText(repo))
	issues := tk.Validate()
	if len(issues) != 0 {
		t.Fatalf("valid ticket produced issues: %+v", issues)
	}
	if tk.Slug != "sample" || tk.Team != "off" || tk.Scale != "S" {
		t.Errorf("defaults/fields wrong: %+v", tk)
	}
	if len(tk.Acceptance) != 2 || len(tk.NotDo) != 2 {
		t.Errorf("acceptance=%d notdo=%d", len(tk.Acceptance), len(tk.NotDo))
	}
	if tk.Created.Year() != 2026 {
		t.Errorf("created not parsed: %v", tk.Created)
	}
	if !strings.Contains(tk.body, "需求描述") {
		t.Errorf("body not captured")
	}
}

func TestValidateRules(t *testing.T) {
	repo := mkRepo(t)
	base := validText(repo)
	cases := []struct {
		name   string
		mutate func(string) string
		rule   string
		sev    Severity
	}{
		{"missing title", func(s string) string {
			return strings.Replace(s, "title: 修复 README 拼写错误", `title: ""`, 1)
		}, "required.title", SeverityError},
		{"long title", func(s string) string {
			return strings.Replace(s, "title: 修复 README 拼写错误", "title: 这是一个非常非常非常非常非常非常非常长的标题超过三十个字符限制了吧哈哈哈", 1)
		}, "title.length", SeverityWarn},
		{"missing repo", func(s string) string {
			return strings.Replace(s, "repo: "+repo, `repo: ""`, 1)
		}, "required.repo", SeverityError},
		{"repo missing path", func(s string) string {
			return strings.Replace(s, "repo: "+repo, "repo: /nonexistent-devagent-repo", 1)
		}, "repo.exists", SeverityError},
		{"repo not git", func(s string) string {
			d := t.TempDir()
			return strings.Replace(s, "repo: "+repo, "repo: "+d, 1)
		}, "repo.git", SeverityError},
		{"dpms invalid", func(s string) string {
			return strings.Replace(s, "dpms: none", "dpms: abc", 1)
		}, "dpms.value", SeverityError},
		{"dpms missing", func(s string) string {
			return strings.Replace(s, "dpms: none", `dpms: ""`, 1)
		}, "required.dpms", SeverityError},
		{"test_cmd echo rc", func(s string) string {
			return strings.Replace(s, `test_cmd: grep -q "the quick brown fox" README.md && ! grep -q "teh" README.md`, `test_cmd: grep -q the README.md; echo rc=$?`, 1)
		}, "testcmd.echo_rc", SeverityError},
		{"test_cmd syntax only", func(s string) string {
			return strings.Replace(s, `test_cmd: grep -q "the quick brown fox" README.md && ! grep -q "teh" README.md`, `test_cmd: bash -n README.md`, 1)
		}, "testcmd.syntax_only", SeverityWarn},
		{"missing scope", func(s string) string {
			return strings.Replace(s, "scope: README.md\n", `scope: []`+"\n", 1)
		}, "required.scope", SeverityError},
		{"scope absolute", func(s string) string {
			return strings.Replace(s, "scope: README.md", "scope: /etc/passwd", 1)
		}, "scope.relative", SeverityError},
		{"priority missing", func(s string) string {
			return strings.Replace(s, "priority: 2", "priority: 0", 1)
		}, "required.priority", SeverityError},
		{"created invalid", func(s string) string {
			return strings.Replace(s, "created: 2026-12-24", "created: nope", 1)
		}, "required.created", SeverityError},
		{"team invalid", func(s string) string {
			return strings.Replace(s, "team: off", "team: mixed", 1)
		}, "team.value", SeverityError},
		{"scale invalid", func(s string) string {
			return strings.Replace(s, "scale: S", "scale: XXL", 1)
		}, "scale.value", SeverityError},
		{"timeout negative", func(s string) string {
			return strings.Replace(s, "scale: S", "scale: S\ntimeout_min: -1", 1)
		}, "timeout.invalid", SeverityError},
		{"acceptance heading wrong level", func(s string) string {
			return strings.Replace(s, "## 验收标准", "### 验收标准", 1)
		}, "acceptance.heading", SeverityError},
		{"acceptance empty", func(s string) string {
			return strings.Replace(s, "- [ ] README.md 包含 the quick brown fox\n- [ ] README.md 不再包含 teh\n", "没有勾选项。\n", 1)
		}, "acceptance.empty", SeverityError},
		{"notdo too few", func(s string) string {
			return strings.Replace(s, "- 不改动仓库其他内容\n", "", 1)
		}, "notdo.count", SeverityError},
		{"placeholder", func(s string) string {
			return strings.Replace(s, "## 需求描述\n", "## 需求描述\n<动词开头·≤30字>\n", 1)
		}, "placeholder.residual", SeverityError},
		{"open scope with full", func(s string) string {
			s = strings.Replace(s, "team: off", "team: full", 1)
			return strings.Replace(s, "## 需求描述\n", "## 需求描述\n自行判断怎么改。\n", 1)
		}, "open_scope.team_full", SeverityError},
		{"open scope with off", func(s string) string {
			return strings.Replace(s, "## 需求描述\n", "## 需求描述\n自行判断怎么改。\n", 1)
		}, "open_scope.team_off", SeverityWarn},
		{"stash conflict", func(s string) string {
			return strings.Replace(s, "## 需求描述\n", "## 需求描述\ngit stash 后用 stash@{0} 验证。\n", 1)
		}, "stash.conflict", SeverityError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tk := parse(t, repo, c.mutate(base))
			issues := tk.Validate()
			if !hasRule(issues, c.rule, c.sev) {
				t.Errorf("rule %s (%s) not reported; issues=%+v", c.rule, c.sev, issues)
			}
		})
	}
}

func TestStashNonDestructiveAllowed(t *testing.T) {
	repo := mkRepo(t)
	s := strings.Replace(validText(repo), "## 需求描述\n", "## 需求描述\ngit stash show stash@{0} 查看即可。\n", 1)
	issues := parse(t, repo, s).Validate()
	if hasRule(issues, "stash.conflict", SeverityError) {
		t.Errorf("non-destructive stash verification should be allowed")
	}
}

func TestSlugEmpty(t *testing.T) {
	repo := mkRepo(t)
	tk, err := ParseBytes([]byte(validText(repo)))
	if err != nil {
		t.Fatal(err)
	}
	// ParseBytes leaves Slug empty (Parse fills it from the filename).
	if !hasRule(tk.Validate(), "slug.empty", SeverityError) {
		t.Errorf("expected slug.empty from Validate on ParseBytes ticket")
	}
}

func TestParseFileAndSlug(t *testing.T) {
	repo := mkRepo(t)
	dir := t.TempDir()
	p1 := filepath.Join(dir, "2026-12-24-my-task.md")
	if err := os.WriteFile(p1, []byte(validText(repo)), 0o644); err != nil {
		t.Fatal(err)
	}
	tk, err := Parse(p1)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Slug != "my-task" || tk.FilePath != p1 {
		t.Errorf("slug=%q filepath=%q", tk.Slug, tk.FilePath)
	}
	if SlugFromFilename("raw.md") != "raw" {
		t.Errorf("slug without date prefix wrong")
	}
	p2 := filepath.Join(dir, "plain.md")
	_ = os.WriteFile(p2, []byte(validText(repo)), 0o644)
	tk2, err := Parse(p2)
	if err != nil {
		t.Fatal(err)
	}
	if tk2.Slug != "plain" {
		t.Errorf("slug=%q", tk2.Slug)
	}
}

func TestParseErrors(t *testing.T) {
	bad := []string{
		"no frontmatter at all",
		"---\ntitle: x\n",                // unterminated
		"---\ntitle: [broken\n---\n## x", // bad yaml
		"---\nscope:\n  nested: x\n---\n",
	}
	for i, s := range bad {
		if _, err := ParseBytes([]byte(s)); err == nil {
			t.Errorf("case %d: expected parse error", i)
		}
	}
	if _, err := Parse("/nonexistent/file.md"); err == nil {
		t.Errorf("missing file should error")
	}
}

func TestScopeListAndComma(t *testing.T) {
	repo := mkRepo(t)
	// YAML list form.
	s := strings.Replace(validText(repo), "scope: README.md", "scope:\n  - README.md\n  - docs/", 1)
	tk := parse(t, repo, s)
	if len(tk.Scope) != 2 || tk.Scope[1] != "docs/" {
		t.Errorf("scope list parse: %+v", tk.Scope)
	}
	// CRLF tolerated.
	crlf := strings.ReplaceAll(validText(repo), "\n", "\r\n")
	if _, err := ParseBytes([]byte(crlf)); err != nil {
		t.Errorf("crlf should parse: %v", err)
	}
}

func TestCheckboxAndBulletVariants(t *testing.T) {
	repo := mkRepo(t)
	s := strings.Replace(validText(repo), "- [ ] README.md 包含 the quick brown fox\n- [ ] README.md 不再包含 teh\n", "* [x] star done\n- [X] upper done\n- [ ]\n", 1)
	tk := parse(t, repo, s)
	if len(tk.Acceptance) != 3 {
		t.Errorf("acceptance=%v", tk.Acceptance)
	}
	if _, ok := parseCheckbox("- plain bullet"); ok {
		t.Errorf("plain bullet is not a checkbox")
	}
	if _, ok := parseBullet("- [ ] box"); ok {
		t.Errorf("checkbox must not count as a 不做 bullet")
	}
	if _, ok := parseBullet("plain"); ok {
		t.Errorf("plain text is not a bullet")
	}
	if got, ok := parseBullet("* star bullet"); !ok || got != "star bullet" {
		t.Errorf("star bullet parse failed")
	}
}

func TestSplitAndHelpers(t *testing.T) {
	errs, warns := Split([]Issue{
		{Severity: SeverityError, Rule: "a", Msg: "m"},
		{Severity: SeverityWarn, Rule: "b", Msg: "n"},
	})
	if len(errs) != 1 || len(warns) != 1 || !HasErrors(errs) || HasErrors(warns) {
		t.Errorf("split wrong")
	}
	if HasErrors(nil) {
		t.Errorf("nil issues has no errors")
	}
	is := Issue{Severity: SeverityError, Rule: "r", Msg: "m"}
	if !strings.Contains(is.String(), "ERROR [r] m") || is.String() == "" {
		t.Errorf("issue string = %q", is.String())
	}
	if (Issue{Severity: SeverityWarn, Rule: "r", Line: 3, Msg: "m"}).String() == "" {
		t.Errorf("issue string empty")
	}
}

func TestCodeFenceIsOpaque(t *testing.T) {
	repo := mkRepo(t)
	s := strings.Replace(validText(repo),
		"## 验收标准\n- [ ] README.md 包含 the quick brown fox\n- [ ] README.md 不再包含 teh\n",
		"## 验收标准\n- [ ] README.md 包含 the quick brown fox\n\n```bash\n# comment inside fence\n- [ ] NOT a checkbox (inside fence)\n```\n\n- [ ] README.md 不再包含 teh\n", 1)
	tk := parse(t, repo, s)
	if len(tk.Acceptance) != 2 {
		t.Fatalf("acceptance = %v", tk.Acceptance)
	}
	if tk.Acceptance[1] != "README.md 不再包含 teh" {
		t.Errorf("second acceptance item = %q", tk.Acceptance[1])
	}
	// A '#' inside a fence under 不做 must not break bullet collection.
	s2 := strings.Replace(validText(repo),
		"### 不做\n- 不修改其他文件\n- 不改动仓库其他内容\n",
		"### 不做\n```\n# not a heading\n```\n- 不修改其他文件\n- 不改动仓库其他内容\n", 1)
	tk2 := parse(t, repo, s2)
	if len(tk2.NotDo) != 2 {
		t.Errorf("notdo after fence = %v", tk2.NotDo)
	}
}

func TestHashWithoutSpaceIsNotHeading(t *testing.T) {
	repo := mkRepo(t)
	s := strings.Replace(validText(repo),
		"## 验收标准\n- [ ] README.md 包含 the quick brown fox\n",
		"## 验收标准\n#标签不是标题\n- [ ] README.md 包含 the quick brown fox\n", 1)
	tk := parse(t, repo, s)
	if len(tk.Acceptance) != 2 {
		t.Errorf("acceptance = %v (a '#' line without space must not reset the section)", tk.Acceptance)
	}
}

func TestEchoRCTrailingPipe(t *testing.T) {
	repo := mkRepo(t)
	base := validText(repo)
	s := strings.Replace(base,
		`test_cmd: grep -q "the quick brown fox" README.md && ! grep -q "teh" README.md`,
		`test_cmd: grep -q the README.md; echo rc=$? | cat`, 1)
	issues := parse(t, repo, s).Validate()
	if !hasRule(issues, "testcmd.echo_rc", SeverityError) {
		t.Errorf("echo rc masked by trailing pipe should still be flagged: %+v", issues)
	}
}
