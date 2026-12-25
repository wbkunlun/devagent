package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wbkunlun/devagent/internal/config"
	"github.com/wbkunlun/devagent/internal/executor"
	"github.com/wbkunlun/devagent/internal/gate"
	"github.com/wbkunlun/devagent/internal/llm"
	"github.com/wbkunlun/devagent/internal/queue"
	"github.com/wbkunlun/devagent/internal/retro"
	"github.com/wbkunlun/devagent/internal/review"
	"github.com/wbkunlun/devagent/internal/runner"
	"github.com/wbkunlun/devagent/internal/state"
)

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	cfgPath := fs.String("config", "", "path to devagent.yaml")
	queueRoot := fs.String("queue-root", "", "override queue_root")
	stateDir := fs.String("state-dir", "", "override state_dir")
	auditDir := fs.String("audit-dir", "", "override audit_dir")
	adapterScript := fs.String("adapter-script", "", "override adapter script path")
	schedule := fs.String("schedule", "", "override schedule mode (free|window)")
	nowStr := fs.String("now", "", "inject clock (RFC3339)")
	force := fs.Bool("force", false, "bypass the schedule window")
	fresh := fs.Int("freshness-seconds", -1, "override freshness_seconds")
	verifyBudget := fs.Int("verify-budget", -1, "override verify_budget")
	pushOnGreen := fs.Bool("push-on-green", false, "push after gates are green")
	reviewMode := fs.String("review", "stub", "reviewer: stub | api")
	llmModel := fs.String("llm-model", "", "model name for review=api (default $DEVAGENT_LLM_MODEL)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent run:", err)
		return 1
	}
	if *queueRoot != "" {
		cfg.QueueRoot = *queueRoot
	}
	if *stateDir != "" {
		cfg.StateDir = *stateDir
	}
	if *auditDir != "" {
		cfg.AuditDir = *auditDir
	}
	if *adapterScript != "" {
		cfg.Adapter.Script = *adapterScript
	}
	if *schedule != "" {
		cfg.Schedule.Mode = *schedule
	}
	if *fresh >= 0 {
		cfg.FreshnessSeconds = *fresh
	}
	if *verifyBudget >= 0 {
		cfg.VerifyBudget = *verifyBudget
	}
	if *pushOnGreen {
		cfg.PushOnGreen = true
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "devagent run:", err)
		return 1
	}

	clk, err := parseNow(*nowStr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent run:", err)
		return 1
	}

	audit, err := state.OpenAudit(cfg.AuditDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent run:", err)
		return 1
	}
	q, err := queue.Open(cfg.QueueRoot, clk.Now, audit)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent run:", err)
		return 1
	}
	ledger, err := retro.Open(filepath.Join(cfg.StateDir, "retro.json"), clk.Now)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent run:", err)
		return 1
	}

	adapter, err := buildAdapter(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent run:", err)
		return 2
	}
	// Enforced boundary (delta spec 边界): with the cli adapter the worktree is
	// removed after diff extraction, so the post-approve push would always run
	// against a deleted directory. Refuse the combination at startup instead
	// of burning every ticket on a guaranteed push failure.
	if cfg.PushOnGreen && cfg.Adapter.Kind == "cli" {
		fmt.Fprintln(os.Stderr, "devagent run: push_on_green is not supported with adapter.kind=cli (push/PR 策略未实现)")
		return 2
	}

	var policy gate.Policy
	switch cfg.Schedule.Mode {
	case "free":
		policy = gate.FreePolicy{}
	case "window":
		policy = gate.WindowPolicy{W: gate.Window{
			StartHM:     cfg.Schedule.Window.StartHM,
			EndHM:       cfg.Schedule.Window.EndHM,
			WeekendOpen: cfg.Schedule.Window.WeekendOpen,
		}}
	default:
		fmt.Fprintf(os.Stderr, "devagent run: unsupported schedule mode %q\n", cfg.Schedule.Mode)
		return 2
	}

	caller := os.Getenv("DEVAGENT_CALLER")
	if caller == "" {
		caller = "manual"
	}

	model := *llmModel
	if model == "" {
		model = os.Getenv("DEVAGENT_LLM_MODEL")
	}
	reviewer, err := buildReviewer(*reviewMode, model, audit, os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent run:", err)
		return 1
	}

	r := &runner.Runner{
		Queue:    q,
		Adapter:  adapter,
		Reviewer: reviewer,
		Ledger:   ledger,
		Audit:    audit,
		Clock:    clk,
		Policy:   policy,
		Trigger:  gate.Trigger{Argv: append([]string(nil), os.Args...), CallerChain: caller},
		Config: runner.Config{
			VerifyBudget:  cfg.VerifyBudget,
			FreshnessSkip: time.Duration(cfg.FreshnessSeconds) * time.Second,
			PushOnGreen:   cfg.PushOnGreen,
			NoProxy:       cfg.NoProxy,
		},
		Force: *force,
	}
	sum, err := r.RunOnce(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent run:", err)
		return 1
	}
	out, _ := json.Marshal(sum)
	fmt.Println(string(out))
	return 0
}

func buildAdapter(cfg *config.Config) (executor.Adapter, error) {
	switch cfg.Adapter.Kind {
	case "", "script":
		// Fail at startup instead of burning every pending ticket through
		// ScriptAdapter.Prepare's per-ticket "missing a script" error.
		if strings.TrimSpace(cfg.Adapter.Script) == "" {
			return nil, errors.New("adapter.kind=script requires adapter.script")
		}
		return &executor.ScriptAdapter{Script: cfg.Adapter.Script, NoProxy: cfg.NoProxy}, nil
	case "cli":
		if len(cfg.Adapter.Command) == 0 {
			return nil, errors.New("adapter.kind=cli requires adapter.command")
		}
		return &executor.CliAdapter{Command: cfg.Adapter.Command, NoProxy: cfg.NoProxy, EnvPass: cfg.Adapter.EnvPass}, nil
	default:
		return nil, fmt.Errorf("unsupported adapter kind %q", cfg.Adapter.Kind)
	}
}

const reviewStaticSystem = "devagent independent review. You are read-only: judge the diff against the ticket scope and acceptance criteria, then answer with a single JSON object."

// buildReviewer selects the reviewer: deterministic stub (default) or the
// model-backed ApiReviewer (credential-gated through env).
func buildReviewer(mode, model string, audit *state.Audit, getenv func(string) string) (review.Reviewer, error) {
	switch mode {
	case "", "stub":
		return review.NewStubReviewer(audit), nil
	case "api":
		base := getenv("DEVAGENT_LLM_BASE_URL")
		key := getenv("DEVAGENT_LLM_API_KEY")
		if base == "" {
			return nil, errors.New("review=api requires DEVAGENT_LLM_BASE_URL")
		}
		if model == "" {
			return nil, errors.New("review=api requires --llm-model or DEVAGENT_LLM_MODEL")
		}
		client := &llm.HTTPClient{BaseURL: base, APIKey: key, MaxTokens: 2048}
		return &review.ApiReviewer{Client: client, Model: model, System: reviewStaticSystem}, nil
	default:
		return nil, fmt.Errorf("unknown --review %q (want stub|api)", mode)
	}
}
