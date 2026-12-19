package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// checkout makes a git repository at dir whose origin is github.com/<slug>, the way sibling lanes are cloned.
func checkout(t *testing.T, dir, slug string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"init", "-q", "-b", "main", dir},
		{"-C", dir, "remote", "add", "origin", "git@github.com:" + slug + ".git"},
	} {
		//nolint:gosec // G204: git with fixed test arguments
		if out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func TestWorkspace_SiblingCheckoutsShareOneBoard(t *testing.T) {
	h := newHarness(t)
	t.Setenv("TK_PROJECT", "")
	h.env["TK_OFFLINE"] = "1"

	ws, outside := filepath.Join(h.dir, "work"), filepath.Join(h.dir, "elsewhere")
	irm, hq, tool := filepath.Join(ws, "irm-1-review"), filepath.Join(ws, "hq-0-cero"), filepath.Join(ws, "tool-1")
	checkout(t, irm, "coverbasedev/irm")
	checkout(t, hq, "coverbasedev/hq")
	checkout(t, tool, "acme/tool")
	checkout(t, filepath.Join(outside, "tool-2"), "acme/tool")

	in := func(dir string, args ...string) string {
		h.t.Helper()
		h.dir = dir

		return strings.TrimSpace(h.ok(args...))
	}

	before := in(irm, "create", "Upload check", "--start", "-q")
	in(hq, "create", "Review prompt", "-q")
	in(tool, "create", "Tool fix", "--start", "-q")
	docs := in(filepath.Join(outside, "tool-2"), "create", "Tool docs", "--start", "-q")

	if !strings.HasPrefix(before, "irm-") {
		t.Fatalf("an irm checkout outside any workspace files under irm, got %s", before)
	}

	h.contains(in(ws, "init", "--dry-run"), "would move 1 item(s) from github.com/coverbasedev/irm: "+before)
	h.excludes(in(irm, "list"), "Review prompt")

	h.contains(in(ws, "init"), "moved 1 item(s) from github.com/coverbasedev/irm: "+before,
		"moved 1 item(s) from github.com/coverbasedev/hq", "moved 1 item(s) from github.com/acme/tool",
		"kept 1 on github.com/acme/tool, which is also used in", "tool-2: "+docs)

	h.contains(in(hq, "where"), "project:  "+ws, "repo:     github.com/coverbasedev/hq")
	after := in(hq, "create", "Retro", "-q")

	board := in(irm, "list")
	h.contains(board, before, "Review prompt", after, "Tool fix")
	h.excludes(board, "Tool docs")
	h.contains(in(ws, "show", before), "repo:", "github.com/coverbasedev/irm")
	h.contains(in(irm, "show", after), "github.com/coverbasedev/hq")
	h.contains(in(filepath.Join(outside, "tool-2"), "list"), "Tool docs")

	h.contains(in(hq, "create", "Recheck upload", "-t", "followup", "--until", "irm#22140"),
		"coverbasedev/irm#22140")

	if out, err := h.run("create", "x", "-t", "followup", "--until", "nope#1"); err == nil {
		t.Errorf("a repo#N outside the workspace should be refused:\n%s", out)
	}

	t.Setenv("TK_PROJECT", "override/key")
	h.contains(in(irm, "where"), "project:  override/key")
}
