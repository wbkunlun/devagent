package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wbkunlun/devagent/internal/config"
	"github.com/wbkunlun/devagent/internal/executor"
	"github.com/wbkunlun/devagent/internal/llm"
	"github.com/wbkunlun/devagent/internal/review"
	"github.com/wbkunlun/devagent/internal/state"
)

func TestBuildAdapter(t *testing.T) {
	a, err := buildAdapter(&config.Config{Adapter: config.AdapterConfig{Kind: "script", Script: "/tmp/a.sh"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.(*executor.ScriptAdapter); !ok {
		t.Errorf("script kind => %T", a)
	}
	b, err := buildAdapter(&config.Config{Adapter: config.AdapterConfig{Kind: "cli", Command: []string{"claude", "-p"}, EnvPass: []string{"X"}}})
	if err != nil {
		t.Fatal(err)
	}
	ca, ok := b.(*executor.CliAdapter)
	if !ok || len(ca.Command) != 2 || len(ca.EnvPass) != 1 {
		t.Errorf("cli kind => %T %+v", b, b)
	}
	if _, err := buildAdapter(&config.Config{Adapter: config.AdapterConfig{Kind: "nope"}}); err == nil {
		t.Error("unknown adapter kind must error")
	}
	// Empty kind maps to the script adapter (default) — with a script present.
	c, err := buildAdapter(&config.Config{Adapter: config.AdapterConfig{Script: "/tmp/a.sh"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.(*executor.ScriptAdapter); !ok {
		t.Errorf("empty kind => %T", c)
	}
	// kind=cli without a command must error (mirrors config.Validate).
	if _, err := buildAdapter(&config.Config{Adapter: config.AdapterConfig{Kind: "cli"}}); err == nil {
		t.Error("cli without command must error")
	}
	// A script kind without a script must fail at startup, not per ticket.
	if _, err := buildAdapter(&config.Config{}); err == nil {
		t.Error("script kind without adapter.script must error")
	}
	if _, err := buildAdapter(&config.Config{Adapter: config.AdapterConfig{Kind: "script", Script: "   "}}); err == nil {
		t.Error("blank adapter.script must error")
	}
}

func TestCmdRunRejectsPushOnGreenWithCliAdapter(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "devagent.yaml")
	yaml := "" +
		"queue_root: " + filepath.Join(dir, "q") + "\n" +
		"state_dir: " + filepath.Join(dir, "s") + "\n" +
		"audit_dir: " + filepath.Join(dir, "a") + "\n" +
		"adapter:\n" +
		"  kind: cli\n" +
		"  command: [\"true\"]\n" +
		"push_on_green: true\n"
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := cmdRun([]string{"--config", cfgPath}); rc != 2 {
		t.Errorf("push_on_green + cli adapter rc = %d, want 2 (startup refusal)", rc)
	}
	// Without push_on_green the same config builds fine (no startup refusal).
	yamlOk := strings.Replace(yaml, "push_on_green: true", "push_on_green: false", 1)
	if err := os.WriteFile(cfgPath, []byte(yamlOk), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc := cmdRun([]string{"--config", cfgPath, "--queue-root", filepath.Join(dir, "q2")}); rc != 0 {
		t.Errorf("cli adapter without push_on_green rc = %d, want 0", rc)
	}
}

func TestBuildReviewer(t *testing.T) {
	audit, err := state.OpenAudit(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	// default/stub
	r, err := buildReviewer("", "", audit, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.(*review.StubReviewer); !ok {
		t.Errorf("default reviewer => %T", r)
	}
	// explicit stub
	s, err := buildReviewer("stub", "", audit, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.(*review.StubReviewer); !ok {
		t.Errorf("stub reviewer => %T", s)
	}
	// api missing base URL → exact error
	_, errNoBase := buildReviewer("api", "m", audit, env(nil))
	if errNoBase == nil || errNoBase.Error() != "review=api requires DEVAGENT_LLM_BASE_URL" {
		t.Errorf("api reviewer without base URL err = %v", errNoBase)
	}
	// api with base but no model → exact error
	_, errNoModel := buildReviewer("api", "", audit, env(map[string]string{"DEVAGENT_LLM_BASE_URL": "http://x"}))
	if errNoModel == nil || errNoModel.Error() != "review=api requires --llm-model or DEVAGENT_LLM_MODEL" {
		t.Errorf("api reviewer without model err = %v", errNoModel)
	}
	// api ok
	ar, err := buildReviewer("api", "m", audit, env(map[string]string{"DEVAGENT_LLM_BASE_URL": "http://x", "DEVAGENT_LLM_API_KEY": "k"}))
	if err != nil {
		t.Fatal(err)
	}
	api, ok := ar.(*review.ApiReviewer)
	if !ok || api.Model != "m" || api.System == "" {
		t.Errorf("api reviewer => %T %+v", ar, ar)
	}
	if _, ok := api.Client.(*llm.HTTPClient); !ok {
		t.Errorf("api client => %T", api.Client)
	}
	if _, err := buildReviewer("bogus", "", audit, env(nil)); err == nil {
		t.Error("unknown review mode must error")
	}
	_, errMode := buildReviewer("bogus", "", audit, env(nil))
	if errMode == nil || errMode.Error() != `unknown --review "bogus" (want stub|api)` {
		t.Errorf("unknown review mode err = %v", errMode)
	}
}
