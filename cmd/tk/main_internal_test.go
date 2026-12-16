package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/kyleking/taime-keeper/internal/cli"
)

func TestRun(t *testing.T) {
	t.Setenv("TK_DB", t.TempDir()+"/tk.db")
	t.Setenv("TK_PROJECT", "example/main")

	tests := []struct {
		name string
		want string
		args []string
	}{
		{name: "no arguments", want: "Usage:"},
		{name: "version", args: []string{"--version"}, want: "tk dev (commit: none"},
		{name: "help", args: []string{"-h"}, want: "Commands:"},
		{name: "where", args: []string{"where"}, want: "example/main"},
	}

	for _, tt := range tests { //nolint:paralleltest // parent uses t.Setenv for TK_DB and TK_PROJECT
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run(tt.args, strings.NewReader(""), &out, &out); err != nil {
				t.Fatalf("run(%q): %v", tt.args, err)
			}

			if !strings.Contains(out.String(), tt.want) {
				t.Errorf("run(%q) wrote %q, want it to contain %q", tt.args, out.String(), tt.want)
			}
		})
	}
}

// errTest is the error the tests below hand in.
var errTest = errors.New("boom")

// failingWriter refuses every write.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errTest }

func TestRun_ReportsAFailedWrite(t *testing.T) {
	t.Parallel()

	if err := run([]string{"--version"}, strings.NewReader(""), failingWriter{}, failingWriter{}); err == nil {
		t.Fatal("run into a failing writer returned no error")
	}
}

func TestReport(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	if code := report(nil, &stderr); code != 0 || stderr.Len() != 0 {
		t.Errorf("report(nil) = %d and wrote %q, want 0 and nothing", code, stderr.String())
	}

	if code := report(errTest, &stderr); code != 1 || stderr.String() != "Error: boom\n" {
		t.Errorf("report(boom) = %d and wrote %q, want 1 and %q", code, stderr.String(), "Error: boom\n")
	}

	if code := report(fmt.Errorf("%w: bad", cli.ErrUsage), &stderr); code != 2 {
		t.Errorf("report(usage) = %d, want 2", code)
	}
}
