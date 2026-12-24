package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wbkunlun/devagent/internal/config"
	"github.com/wbkunlun/devagent/internal/retro"
)

func cmdRetro(args []string) int {
	fs := flag.NewFlagSet("retro", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	ledgerPath := fs.String("ledger", "", "path to the retro ledger (default <state_dir>/retro.json)")
	cfgPath := fs.String("config", "", "path to devagent.yaml")
	nowStr := fs.String("now", "", "inject clock (RFC3339)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "usage: devagent retro [--ledger PATH] [--config PATH] [--now TS] <list|accept|reject|batch> ...")
		return 2
	}
	clk, err := parseNow(*nowStr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent retro:", err)
		return 1
	}
	lp := *ledgerPath
	if lp == "" {
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "devagent retro:", err)
			return 1
		}
		lp = filepath.Join(cfg.StateDir, "retro.json")
	}
	l, err := retro.Open(lp, clk.Now)
	if err != nil {
		fmt.Fprintln(os.Stderr, "devagent retro:", err)
		return 1
	}

	switch rest[0] {
	case "list":
		for _, it := range l.Items {
			fmt.Printf("%s [%s] %s (recurrences=%d)\n", it.ID, it.Status, it.Title, it.Recurrences)
		}
		return 0
	case "accept":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "usage: devagent retro accept <id>")
			return 2
		}
		if err := l.Accept(rest[1]); err != nil {
			fmt.Fprintln(os.Stderr, "devagent retro:", err)
			return 1
		}
	case "reject":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, `usage: devagent retro reject <id> --reason "<file:line ...>"`)
			return 2
		}
		sub := flag.NewFlagSet("reject", flag.ContinueOnError)
		reason := sub.String("reason", "", "rejection reason with file:line evidence")
		if err := sub.Parse(rest[2:]); err != nil {
			return 2
		}
		if sub.NArg() > 0 {
			fmt.Fprintln(os.Stderr, `usage: devagent retro reject <id> --reason "<file:line ...>"`)
			return 2
		}
		if *reason == "" {
			fmt.Fprintln(os.Stderr, `usage: devagent retro reject <id> --reason "<file:line ...>"`)
			return 2
		}
		if err := l.Reject(rest[1], *reason); err != nil {
			fmt.Fprintln(os.Stderr, "devagent retro:", err)
			return 1
		}
	case "batch":
		sub := flag.NewFlagSet("batch", flag.ContinueOnError)
		queueRoot := sub.String("queue-root", "", "queue root")
		repo := sub.String("repo", "", "target repo (must be a git repo)")
		testCmd := sub.String("test-cmd", "", "test_cmd for the batch ticket")
		scope := sub.String("scope", "", "comma-separated scope")
		priority := sub.Int("priority", 5, "priority")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		if sub.NArg() > 0 {
			fmt.Fprintln(os.Stderr, "usage: devagent retro batch --queue-root DIR --repo DIR --test-cmd CMD --scope LIST [--priority N]")
			return 2
		}
		var scopeList []string
		for _, s := range strings.Split(*scope, ",") {
			if s = strings.TrimSpace(s); s != "" {
				scopeList = append(scopeList, s)
			}
		}
		path, err := l.WritePendingBatch(*queueRoot, *repo, *testCmd, scopeList, *priority, clk.Now())
		if err != nil {
			fmt.Fprintln(os.Stderr, "devagent retro:", err)
			return 1
		}
		fmt.Println(path)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "devagent retro: unknown subcommand %q\n", rest[0])
		return 2
	}
	if err := l.Save(); err != nil {
		fmt.Fprintln(os.Stderr, "devagent retro:", err)
		return 1
	}
	return 0
}
