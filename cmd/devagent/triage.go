package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/wbkunlun/devagent/internal/config"
	"github.com/wbkunlun/devagent/internal/state"
	"github.com/wbkunlun/devagent/internal/triage"
)

func cmdTriage(args []string) int {
	fs := flag.NewFlagSet("triage", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	cfgPath := fs.String("config", "", "path to devagent.yaml")
	stateDir := fs.String("state-dir", "", "override state_dir")
	auditDir := fs.String("audit-dir", "", "override audit_dir")
	findingsPath := fs.String("findings", "-", "findings JSON file ('-' = stdin)")
	nowStr := fs.String("now", "", "inject clock (RFC3339)")
	cooldown := fs.Int("model-cooldown-rounds", -1, "override model_cooldown_rounds")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent triage:", err)
		return 1
	}
	if *stateDir != "" {
		cfg.StateDir = *stateDir
	}
	if *auditDir != "" {
		cfg.AuditDir = *auditDir
	}
	clk, err := parseNow(*nowStr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent triage:", err)
		return 1
	}

	var raw []byte
	if *findingsPath == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(*findingsPath)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent triage:", err)
		return 1
	}
	var findings []triage.Finding
	if err := json.Unmarshal(raw, &findings); err != nil {
		fmt.Fprintf(os.Stderr, "devagent triage: parse findings: %v\n", err)
		return 1
	}

	st, err := state.Open(cfg.StateDir, clk.Now)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent triage:", err)
		return 1
	}
	audit, err := state.OpenAudit(cfg.AuditDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent triage:", err)
		return 1
	}
	cd := cfg.ModelCooldownRounds
	if *cooldown >= 0 {
		cd = *cooldown
	}
	eng := triage.NewEngine(
		triage.Config{CooldownRounds: cd, DefaultSnoozeH: 12},
		triage.DefaultRules(),
		&triage.StubJudge{},
		&triage.AuditEscalator{Store: st, Audit: audit},
		st, audit,
	)
	decs, err := eng.RunRound(context.Background(), findings)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent triage:", err)
		return 1
	}
	if decs == nil {
		decs = []triage.Decision{}
	}
	out := struct {
		Decisions []triage.Decision `json:"decisions"`
	}{Decisions: decs}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
	return 0
}
