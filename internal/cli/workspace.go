package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/checkout"
	"github.com/kyleking/taime-keeper/internal/project"
	"github.com/kyleking/taime-keeper/internal/store"
)

func cmdInit(ctx context.Context, a *app, args []string) error {
	fs := a.flags("init", `[--prefix tk] [--dry-run]

In a repository, registers its plan. In a folder outside any repository, makes the
folder a workspace: every checkout under it, of any repository, shares its board.
Items already filed under a repository or folder used only inside the workspace move
onto its board, keeping their ids and repository.`)
	prefix := fs.String("prefix", "", "id prefix for new issues (default derived from the repo or folder name)")
	dryRun := fs.Bool("dry-run", false, "workspace only: list what would move onto its board, and change nothing")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	proj, err := a.st.EnsureProject(ctx, a.proj.Key, *prefix, !*dryRun)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if a.proj.Repo != "" || !filepath.IsAbs(proj.Key) || os.Getenv("TK_PROJECT") != "" {
		a.printf("project %s, prefix %s\n", proj.Key, proj.Prefix)

		return nil
	}

	return a.initWorkspace(ctx, proj, *dryRun)
}

// adoption is a project used inside a workspace: the items and sessions that move onto the
// workspace's board, and the items that stay because the project is also used outside it.
type adoption struct {
	key      string
	repo     string
	move     []string
	keep     []string
	sessions []string
	outside  []string
}

// adoptions answers every other project used inside ws: a folder under it, a repository with a
// checkout under it, or one whose issues or sessions ran under it. A project also used outside
// ws keeps the items not claimed inside it.
func (a *app) adoptions(ctx context.Context, ws string) ([]adoption, error) {
	keys, err := a.st.ProjectKeys(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	locations, err := a.st.ProjectLocations(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	cloned := map[string]bool{}
	if dirs, err := checkout.List(ws); err == nil {
		for _, remote := range checkout.Remotes(ctx, dirs) {
			cloned[remote] = true
		}
	}

	var out []adoption

	for _, key := range keys {
		ad, ok, err := a.adoption(ctx, ws, key, cloned[key], locations[key])
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, ad)
		}
	}

	return out, nil
}

// used answers whether key is used inside ws, and where outside it.
func used(ws, key string, cloned bool, locations []string) (bool, []string) {
	if key == ws {
		return false, nil
	}

	if filepath.IsAbs(key) && project.Within(key, ws) {
		return true, nil
	}

	inside := cloned

	var outside []string

	for _, loc := range locations {
		if project.Within(loc, ws) {
			inside = true
		} else {
			outside = append(outside, loc)
		}
	}

	return inside, outside
}

func (a *app) adoption(ctx context.Context, ws, key string, cloned bool, locations []string) (adoption, bool, error) {
	ad := adoption{key: key}

	if !filepath.IsAbs(key) {
		ad.repo = key
	}

	inside, outside := used(ws, key, cloned, locations)
	if !inside {
		return ad, false, nil
	}

	ad.outside = outside

	issues, err := a.st.ListIssues(ctx, store.Filter{Project: key})
	if err != nil {
		return ad, false, err //nolint:wrapcheck // store errors carry context
	}

	for k := range issues {
		if len(ad.outside) == 0 || issues[k].Worktree != "" && project.Within(issues[k].Worktree, ws) {
			ad.move = append(ad.move, issues[k].ID)
		} else {
			ad.keep = append(ad.keep, issues[k].ID)
		}
	}

	sessions, err := a.st.Sessions(ctx, key, time.Time{})
	if err != nil {
		return ad, false, err //nolint:wrapcheck // store errors carry context
	}

	for k := range sessions {
		if project.Within(sessions[k].Worktree, ws) {
			ad.sessions = append(ad.sessions, sessions[k].ID)
		}
	}

	return ad, true, nil
}

func (a *app) initWorkspace(ctx context.Context, proj store.Project, dryRun bool) error {
	ads, err := a.adoptions(ctx, proj.Key)
	if err != nil {
		return err
	}

	verb := "moved"
	if dryRun {
		verb = "would move"
	} else if err := a.st.SetWorkspace(ctx, proj.Key); err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	a.printf("workspace %s, prefix %s\n", proj.Key, proj.Prefix)

	for k := range ads {
		ad := &ads[k]

		if !dryRun {
			whole := ""
			if len(ad.keep) == 0 {
				whole = ad.key
			}

			if err := a.st.Move(ctx, a.actor, proj.Key, ad.repo, ad.move, ad.sessions, whole); err != nil {
				return err //nolint:wrapcheck // store errors carry context
			}
		}

		if len(ad.move) > 0 {
			a.printf("%s %d item(s) from %s: %s\n", verb, len(ad.move), ad.key, strings.Join(ad.move, ", "))
		}

		if len(ad.keep) > 0 {
			a.printf("  kept %d on %s, which is also used in %s: %s\n", len(ad.keep), ad.key,
				strings.Join(ad.outside, ", "), strings.Join(ad.keep, ", "))
		}
	}

	return nil
}
