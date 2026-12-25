// Package config loads devagent's YAML configuration with sane defaults.
//
// The schedule mode defaults to "free": no clock restriction — the runtime or
// the caller decides when to work. "window" keeps the legacy time-window
// behaviour as an opt-in option.
package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// WindowConfig is the optional time window (HHMM).
type WindowConfig struct {
	StartHM     int  `yaml:"start_hm"`
	EndHM       int  `yaml:"end_hm"`
	WeekendOpen bool `yaml:"weekend_open"`
}

// ScheduleConfig selects the gate policy.
type ScheduleConfig struct {
	Mode   string       `yaml:"mode"` // free (default) | window
	Window WindowConfig `yaml:"window"`
}

// AdapterConfig selects the executor adapter.
type AdapterConfig struct {
	Kind    string   `yaml:"kind"` // script (default) | cli
	Script  string   `yaml:"script"`
	Command []string `yaml:"command"`  // cli: agent CLI argv template ({{PROMPT}} placeholder or stdin)
	EnvPass []string `yaml:"env_pass"` // cli: parent env var names forwarded to the child
}

// Config is the top-level configuration.
type Config struct {
	QueueRoot           string         `yaml:"queue_root"`
	StateDir            string         `yaml:"state_dir"`
	AuditDir            string         `yaml:"audit_dir"`
	Schedule            ScheduleConfig `yaml:"schedule"`
	Adapter             AdapterConfig  `yaml:"adapter"`
	FreshnessSeconds    int            `yaml:"freshness_seconds"`
	VerifyBudget        int            `yaml:"verify_budget"`
	PushOnGreen         bool           `yaml:"push_on_green"`
	NoProxy             string         `yaml:"no_proxy"`
	ModelCooldownRounds int            `yaml:"model_cooldown_rounds"`
}

// Default returns the built-in defaults.
func Default() *Config {
	return &Config{
		QueueRoot: ".devagent/queue",
		StateDir:  ".devagent/state",
		AuditDir:  ".devagent/audit",
		Schedule: ScheduleConfig{
			Mode:   "free",
			Window: WindowConfig{StartHM: 1830, EndHM: 900, WeekendOpen: true},
		},
		Adapter:             AdapterConfig{Kind: "script"},
		FreshnessSeconds:    60,
		VerifyBudget:        1,
		NoProxy:             "127.0.0.1,localhost,::1",
		ModelCooldownRounds: 12,
	}
}

// Load reads a YAML config file on top of the defaults and validates it.
func Load(path string) (*Config, error) {
	c := Default()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("config: %w", err)
		}
		if err := yaml.Unmarshal(b, c); err != nil {
			return nil, fmt.Errorf("config: parse %s: %w", path, err)
		}
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Validate checks field ranges.
func (c *Config) Validate() error {
	switch c.Schedule.Mode {
	case "free", "window":
	default:
		return fmt.Errorf("config: schedule.mode must be free or window (got %q)", c.Schedule.Mode)
	}
	if c.Schedule.Window.StartHM < 0 || c.Schedule.Window.StartHM > 2359 ||
		c.Schedule.Window.EndHM < 0 || c.Schedule.Window.EndHM > 2359 {
		return fmt.Errorf("config: window start_hm/end_hm out of range (0..2359)")
	}
	if c.Schedule.Mode == "window" && c.Schedule.Window.StartHM == c.Schedule.Window.EndHM {
		return fmt.Errorf("config: window start_hm and end_hm must differ when schedule.mode=window")
	}
	switch c.Adapter.Kind {
	case "", "script":
	case "cli":
		if len(c.Adapter.Command) == 0 {
			return fmt.Errorf("config: adapter.kind=cli requires adapter.command")
		}
	default:
		return fmt.Errorf("config: adapter.kind must be script or cli (got %q)", c.Adapter.Kind)
	}
	if c.FreshnessSeconds < 0 {
		return fmt.Errorf("config: freshness_seconds must be >= 0")
	}
	if c.VerifyBudget < 0 {
		return fmt.Errorf("config: verify_budget must be >= 0")
	}
	if c.ModelCooldownRounds < 0 {
		return fmt.Errorf("config: model_cooldown_rounds must be >= 0")
	}
	return nil
}
