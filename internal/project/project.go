// Package project works out which plan a directory belongs to. A directory
// under a workspace (a folder registered with tk init) belongs to that
// workspace, whatever repositories sit in it. Otherwise every clone and
// worktree of one repository shares a plan, so the key is the normalized
// origin URL when there is one, else the repository's common git directory,
// else the directory itself.
package project

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Context is where a command or hook is running.
type Context struct {
	Key    string `json:"key"`
	Prefix string `json:"prefix"`
	// Repo is the normalized origin of the checkout, or "" outside one with an origin.
	Repo     string `json:"repo,omitempty"`
	Worktree string `json:"worktree"`
	Branch   string `json:"branch"`
}

// Detect resolves dir against the registered workspaces. $TK_PROJECT overrides the key.
func Detect(ctx context.Context, dir string, workspaces []string) Context {
	c := Context{Worktree: dir}

	if top := git(ctx, dir, "rev-parse", "--show-toplevel"); top != "" {
		c.Worktree = top
		c.Branch = git(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")

		if url := git(ctx, dir, "config", "--get", "remote.origin.url"); url != "" {
			c.Repo = NormalizeRemote(url)
			c.Key = c.Repo
		} else if common := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir"); common != "" {
			c.Key = strings.TrimSuffix(filepath.ToSlash(common), "/.git")
		}
	}

	if c.Key == "" {
		c.Key = filepath.ToSlash(c.Worktree)
	}

	if ws := Workspace(c.Worktree, workspaces); ws != "" {
		c.Key = ws
	}

	if env := os.Getenv("TK_PROJECT"); env != "" {
		c.Key = env
	}

	c.Prefix = DefaultPrefix(c.Key)

	return c
}

// Workspace answers the innermost workspace that holds dir, or "".
func Workspace(dir string, workspaces []string) string {
	best := ""

	for _, ws := range workspaces {
		if Within(dir, ws) && len(ws) > len(best) {
			best = ws
		}
	}

	return best
}

// Within reports whether path is root or lies under it, through any symlinks (git reports
// /private/tmp for a checkout under /tmp on macOS).
func Within(path, root string) bool {
	rel, err := filepath.Rel(resolved(root), resolved(path))

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func resolved(path string) string {
	path = filepath.FromSlash(path)
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}

	return path
}

func git(ctx context.Context, dir string, args ...string) string {
	//nolint:gosec // G204: always the git binary; args are fixed subcommands from this package
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)

	out, err := cmd.Output()
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(out))
}

var remoteRE = regexp.MustCompile(`^(?:[a-z+]+://)?(?:[^@/]+@)?([^:/]+)[:/](.+?)(?:\.git)?/?$`)

// NormalizeRemote turns git@github.com:o/r.git and https://github.com/o/r
// into github.com/o/r, lowercased, so SSH and HTTPS clones share a plan.
func NormalizeRemote(url string) string {
	url = strings.TrimSpace(url)
	if m := remoteRE.FindStringSubmatch(url); m != nil {
		return strings.ToLower(m[1] + "/" + strings.TrimPrefix(m[2], "/"))
	}

	return strings.ToLower(url)
}

// maxPrefixLen caps a single-word prefix.
const maxPrefixLen = 4

// DefaultPrefix derives a short id prefix from the key's last path element:
// initials for multi-word names (taime-keeper -> tk), else up to four letters.
func DefaultPrefix(key string) string {
	base := strings.ToLower(filepath.Base(key))

	words := strings.FieldsFunc(base, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})

	switch {
	case len(words) == 0:
		return "tk"
	case len(words) == 1:
		if len(words[0]) > maxPrefixLen {
			return words[0][:maxPrefixLen]
		}

		return words[0]
	}

	var b strings.Builder
	for _, w := range words {
		b.WriteByte(w[0])
	}

	return b.String()
}
