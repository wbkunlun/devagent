package main

import (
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
	// Empty kind maps to the script adapter (default).
	c, err := buildAdapter(&config.Config{})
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
