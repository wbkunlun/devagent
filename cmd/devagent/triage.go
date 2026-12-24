package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/wbkunlun/devagent/internal/config"
	"github.com/wbkunlun/devagent/internal/notify"
	"github.com/wbkunlun/devagent/internal/queue"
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
	apply := fs.Bool("apply", false, "execute decisions against the queue/outbox")
	queueRoot := fs.String("queue-root", "", "override queue_root")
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
	innerEsc := &triage.AuditEscalator{Store: st, Audit: audit}
	var esc triage.Escalator = innerEsc
	var q *queue.Queue
	var outbox *notify.Outbox
	if *apply {
		root := cfg.QueueRoot
		if *queueRoot != "" {
			root = *queueRoot
		}
		q, err = queue.Open(root, clk.Now, audit)
		if err != nil {
			fmt.Fprintln(os.Stderr, "devagent triage:", err)
			return 1
		}
		// Hold the queue lock for the whole command so a concurrent run round
		// cannot interleave its renames with triage's.
		release, err := queue.Lock(root)
		if err != nil {
			fmt.Fprintln(os.Stderr, "devagent triage:", err)
			return 1
		}
		defer release()
		outbox, err = notify.Open(filepath.Join(cfg.StateDir, "outbox"), clk.Now)
		if err != nil {
			fmt.Fprintln(os.Stderr, "devagent triage:", err)
			return 1
		}
		esc = &triage.NotifyingEscalator{Inner: innerEsc, Outbox: outbox, Audit: audit, Now: clk.Now}
	}
	eng := triage.NewEngine(
		triage.Config{CooldownRounds: cd, DefaultSnoozeH: 12},
		triage.DefaultRules(),
		&triage.StubJudge{},
		esc,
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
	var applied []triage.Applied
	if *apply && len(decs) > 0 {
		applied, err = triage.Apply(context.Background(), triage.ActionDeps{Queue: q, Store: st, Audit: audit}, findings, decs)
		if err != nil {
			fmt.Fprintln(os.Stderr, "devagent triage:", err)
			return 1
		}
	}
	out := struct {
		Decisions []triage.Decision `json:"decisions"`
		Applied   []triage.Applied  `json:"applied,omitempty"`
	}{Decisions: decs, Applied: applied}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
	return 0
}
