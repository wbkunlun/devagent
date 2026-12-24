// Command devagent is a small, config-driven unattended development runtime.
//
// Subcommands:
//
//	devagent run     consume the queue once (free schedule by default)
//	devagent triage  run one triage round over findings JSON
//	devagent lint    lint ticket files (ERROR blocks enqueueing)
//	devagent retro   improve ledger: list | accept | reject | batch
//	devagent version print the version
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/wbkunlun/devagent/internal/gate"
)

const version = "v0.1.0-skeleton"

// realClock is the composition-root clock. It is the only place in the
// program allowed to call time.Now — everything under internal/ takes a
// Clock (checked by scripts/check_clock.sh).
type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "run":
		os.Exit(cmdRun(os.Args[2:]))
	case "triage":
		os.Exit(cmdTriage(os.Args[2:]))
	case "lint":
		os.Exit(cmdLint(os.Args[2:]))
	case "retro":
		os.Exit(cmdRetro(os.Args[2:]))
	case "version", "-v", "--version":
		fmt.Println("devagent " + version)
		os.Exit(0)
	case "-h", "--help", "help":
		usage()
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "devagent: unknown command %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: devagent <command> [flags]

commands:
  run      consume the queue once (free schedule by default; see --schedule)
  triage   run one triage round over a findings JSON array
  lint     lint ticket files (ERROR blocks enqueueing)
  retro    improve ledger: list | accept | reject | batch
  version  print the version
`)
}

// parseNow builds the clock from --now (RFC3339 or "YYYY-MM-DDTHH:MM").
// An empty value means the real clock.
func parseNow(s string) (gate.Clock, error) {
	if s == "" {
		return realClock{}, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return gate.NewFakeClock(t), nil
		}
	}
	return nil, fmt.Errorf("invalid --now %q (want RFC3339 or YYYY-MM-DDTHH:MM)", s)
}
