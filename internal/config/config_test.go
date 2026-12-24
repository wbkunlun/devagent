package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultAndValidate(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
	if c.Schedule.Mode != "free" {
		t.Errorf("default schedule mode = %q, want free", c.Schedule.Mode)
	}
	if c.FreshnessSeconds != 60 || c.VerifyBudget != 1 || c.ModelCooldownRounds != 12 {
		t.Errorf("unexpected defaults: %+v", c)
	}
	muts := []func(*Config){
		func(c *Config) { c.Schedule.Mode = "night" },
		func(c *Config) { c.Schedule.Window.StartHM = 2400 },
		func(c *Config) { c.Schedule.Window.EndHM = -1 },
		func(c *Config) { c.FreshnessSeconds = -1 },
		func(c *Config) { c.VerifyBudget = -1 },
		func(c *Config) { c.ModelCooldownRounds = -1 },
		func(c *Config) {
			c.Schedule.Mode = "window"
			c.Schedule.Window.StartHM = 900
			c.Schedule.Window.EndHM = 900
		},
	}
	for i, m := range muts {
		cc := Default()
		m(cc)
		if err := cc.Validate(); err == nil {
			t.Errorf("mutation %d should fail validation", i)
		}
	}
}

func TestLoad(t *testing.T) {
	c, err := Load("")
	if err != nil || c.Schedule.Mode != "free" {
		t.Fatalf("Load empty: %+v %v", c, err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("missing file must error")
	}
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.yaml")
	_ = os.WriteFile(bad, []byte("schedule: [broken\n"), 0o644)
	if _, err := Load(bad); err == nil {
		t.Error("bad yaml must error")
	}
	p := filepath.Join(dir, "devagent.yaml")
	yaml := "" +
		"queue_root: /tmp/q\n" +
		"state_dir: /tmp/s\n" +
		"audit_dir: /tmp/a\n" +
		"schedule:\n" +
		"  mode: window\n" +
		"  window:\n" +
		"    start_hm: 1830\n" +
		"    end_hm: 900\n" +
		"    weekend_open: false\n" +
		"adapter:\n" +
		"  kind: script\n" +
		"  script: /tmp/adapter.sh\n" +
		"freshness_seconds: 0\n" +
		"verify_budget: 3\n" +
		"push_on_green: true\n" +
		"no_proxy: example.local\n" +
		"model_cooldown_rounds: 4\n"
	_ = os.WriteFile(p, []byte(yaml), 0o644)
	c2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c2.QueueRoot != "/tmp/q" || c2.Schedule.Mode != "window" || c2.Schedule.Window.WeekendOpen ||
		c2.Adapter.Script != "/tmp/adapter.sh" || c2.FreshnessSeconds != 0 || c2.VerifyBudget != 3 ||
		!c2.PushOnGreen || c2.NoProxy != "example.local" || c2.ModelCooldownRounds != 4 {
		t.Errorf("loaded config = %+v", c2)
	}
	// Partial YAML keeps defaults for untouched fields.
	part := filepath.Join(dir, "part.yaml")
	_ = os.WriteFile(part, []byte("queue_root: /tmp/only\n"), 0o644)
	c3, err := Load(part)
	if err != nil {
		t.Fatal(err)
	}
	if c3.QueueRoot != "/tmp/only" || c3.Schedule.Mode != "free" || c3.Schedule.Window.StartHM != 1830 || c3.VerifyBudget != 1 {
		t.Errorf("partial config merged wrong: %+v", c3)
	}
	// Invalid mode in file fails.
	inv := filepath.Join(dir, "inv.yaml")
	_ = os.WriteFile(inv, []byte("schedule:\n  mode: always\n"), 0o644)
	if _, err := Load(inv); err == nil {
		t.Error("invalid mode must fail")
	}
}

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load("../../devagent.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if c.Adapter.Kind != "cli" || len(c.Adapter.Command) == 0 {
		t.Errorf("example config adapter = %+v", c.Adapter)
	}
}

func TestLoadCLIAdapter(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.yaml")
	yaml := "adapter:\n  kind: cli\n  command: [\"claude\", \"-p\"]\n  env_pass: [\"ANTHROPIC_BASE_URL\"]\n"
	if err := os.WriteFile(p, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Adapter.Kind != "cli" || len(c.Adapter.Command) != 2 || c.Adapter.Command[0] != "claude" || len(c.Adapter.EnvPass) != 1 {
		t.Errorf("cli adapter = %+v", c.Adapter)
	}
	// kind=cli without command must fail validation
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	_ = os.WriteFile(bad, []byte("adapter:\n  kind: cli\n"), 0o644)
	if _, err := Load(bad); err == nil {
		t.Error("cli adapter without command must fail validation")
	}
}
