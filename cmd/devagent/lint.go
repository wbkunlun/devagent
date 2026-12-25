package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/wbkunlun/devagent/internal/ticket"
)

func cmdLint(args []string) int {
	fs := flag.NewFlagSet("lint", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	strict := fs.Bool("strict", false, "treat WARN as failure too")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	files := fs.Args()
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "usage: devagent lint [--strict] <ticket.md>...")
		return 2
	}
	exit := 0
	for _, f := range files {
		t, err := ticket.Parse(f)
		if err != nil {
			fmt.Printf("%s: ERROR [parse] %v\n", f, err)
			fmt.Printf("lint: %s: 1 error(s), 0 warning(s)\n", f)
			exit = 1
			continue
		}
		issues := t.Validate()
		errs, warns := ticket.Split(issues)
		for _, is := range issues {
			fmt.Printf("%s:%d: %s [%s] %s\n", f, is.Line, is.Severity, is.Rule, is.Msg)
		}
		fmt.Printf("lint: %s: %d error(s), %d warning(s)\n", f, len(errs), len(warns))
		if len(errs) > 0 || (*strict && len(warns) > 0) {
			exit = 1
		}
	}
	return exit
}
