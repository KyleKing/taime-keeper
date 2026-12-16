// Package main is the tk command: plan, estimate, and track AI coding-agent
// work across sessions and worktrees.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/x/term"

	"github.com/kyleking/taime-keeper/internal/cli"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	os.Exit(report(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr), os.Stderr))
}

// report prints err, if there is one, and answers the exit code: 2 for usage
// errors, 1 for everything else.
func report(err error, stderr io.Writer) int {
	if err == nil {
		return 0
	}

	fmt.Fprintf(stderr, "Error: %v\n", err) //nolint:errcheck // stderr is the last place left to report to

	if errors.Is(err, cli.ErrUsage) {
		return 2 //nolint:mnd // conventional usage exit code
	}

	return 1
}

// run is the whole program behind main, taking its arguments and streams so a
// test can drive it in process.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) > 0 && (args[0] == "-v" || args[0] == "--version" || args[0] == "version") {
		_, err := fmt.Fprintf(stdout, "tk %s (commit: %s, built: %s)\n", version, commit, date)
		if err != nil {
			return fmt.Errorf("writing output: %w", err)
		}

		return nil
	}

	dir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("reading working directory: %w", err)
	}

	return cli.Run(context.Background(), args, cli.Env{ //nolint:wrapcheck // cli errors carry context
		Stdin: stdin, Stdout: stdout, Stderr: stderr, Getenv: os.Getenv, Dir: dir,
		Interactive: isTerminal(stdin) && isTerminal(stdout),
	})
}

func isTerminal(v any) bool {
	f, ok := v.(*os.File)

	return ok && term.IsTerminal(f.Fd())
}
