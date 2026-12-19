package project_test

import (
	"context"
	"os/exec"
	"testing"

	"github.com/kyleking/taime-keeper/internal/project"
)

func TestNormalizeRemote(t *testing.T) {
	t.Parallel()

	want := "github.com/kyleking/taime-keeper"
	for _, in := range []string{
		"git@github.com:KyleKing/taime-keeper.git",
		"https://github.com/kyleking/taime-keeper",
		"https://user@github.com/kyleking/taime-keeper.git/",
		"ssh://git@github.com/kyleking/taime-keeper.git",
	} {
		if got := project.NormalizeRemote(in); got != want {
			t.Errorf("NormalizeRemote(%q) = %q", in, got)
		}
	}
}

func TestDefaultPrefix(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"github.com/kyleking/taime-keeper": "tk", "github.com/x/my_go_template": "mgt",
		"github.com/x/beads": "bead", "/": "tk", "x/go": "go",
	}
	for in, want := range cases {
		if got := project.DefaultPrefix(in); got != want {
			t.Errorf("DefaultPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDetect(t *testing.T) {
	t.Setenv("TK_PROJECT", "")

	dir := t.TempDir()
	if got := project.Detect(context.Background(), dir, nil); got.Key != dir || got.Worktree != dir {
		t.Errorf("plain dir: %+v", got)
	}

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	for _, args := range [][]string{
		{"init", "-q", "-b", "main", dir},
		{"-C", dir, "remote", "add", "origin", "git@github.com:o/some-repo.git"},
	} {
		//nolint:gosec // G204: git with fixed test arguments
		if out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	got := project.Detect(context.Background(), dir, nil)
	if got.Key != "github.com/o/some-repo" || got.Prefix != "sr" {
		t.Errorf("git dir: %+v", got)
	}

	t.Setenv("TK_PROJECT", "override")

	if got := project.Detect(context.Background(), dir, nil); got.Key != "override" {
		t.Errorf("override: %+v", got)
	}
}
