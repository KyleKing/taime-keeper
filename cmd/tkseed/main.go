// Command tkseed seeds a fresh tk database with a named mock-data scenario, for
// developing and testing the TUI. It is not shipped.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/scenario"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "tkseed: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("tkseed", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: tkseed -list | tkseed [-db path] [-force] <name>") //nolint:errcheck // usage text
		fs.PrintDefaults()
	}

	list := fs.Bool("list", false, "print the scenario names and summaries")
	dbPath := fs.String("db", "", "database to create (default: $TMPDIR/tkseed-<scenario>/tk.db)")
	force := fs.Bool("force", false, "replace an existing database")

	if err := fs.Parse(args); err != nil {
		return err //nolint:wrapcheck // flag already printed the usage
	}

	if *list {
		for _, sc := range scenario.All() {
			if _, err := fmt.Fprintf(stdout, "%-11s %s\n", sc.Name, sc.Summary); err != nil {
				return fmt.Errorf("listing scenarios: %w", err)
			}
		}

		return nil
	}

	if fs.NArg() != 1 {
		fs.Usage()

		return errors.New("want exactly one scenario name") //nolint:err113 // a usage error
	}

	name := fs.Arg(0)
	if *dbPath == "" {
		*dbPath = filepath.Join(os.TempDir(), "tkseed-"+name, "tk.db")
	}

	if err := prepare(*dbPath, *force); err != nil {
		return err
	}

	if err := scenario.Seed(ctx, *dbPath, name, time.Now()); err != nil {
		return err //nolint:wrapcheck // Seed names the path and the scenario
	}

	_, err := fmt.Fprintf(stdout, "export TK_DB=%s\nexport TK_PROJECT=%s\n", shellQuote(*dbPath), scenario.ProjectKey)
	if err != nil {
		return fmt.Errorf("printing exports: %w", err)
	}

	return nil
}

// prepare refuses to touch an existing database unless force is set, then
// clears the database and its WAL files.
func prepare(path string, force bool) error {
	if _, err := os.Stat(path); err == nil && !force {
		return fmt.Errorf("%s exists; pass -force to replace it", path) //nolint:err113 // a usage error
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("checking %s: %w", path, err)
	}

	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing %s: %w", p, err)
		}
	}

	return nil
}

func shellQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
