// Package checkout answers who is using each sibling checkout under a project
// root: the sessions and claimed issues holding it, or the person who reserved it.
// Holds are derived from issues and sessions, so they end when the issue closes or
// the holder releases it, and a holder that went quiet is flagged rather than dropped.
package checkout

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/project"
	"github.com/kyleking/taime-keeper/internal/store"
)

// gitTimeout bounds each git call so one huge repository cannot stall a listing.
const gitTimeout = 10 * time.Second

// Dir is a git checkout directly under a root.
type Dir struct {
	Path   string `json:"path"`
	Branch string `json:"branch,omitempty"`
	Dirty  bool   `json:"dirty"`
}

// Holder is a session or claimed issue using a checkout.
type Holder struct {
	Since  time.Time    `json:"since"`
	Actor  string       `json:"actor"`
	Issue  string       `json:"issue,omitempty"`
	Title  string       `json:"title,omitempty"`
	Status store.Status `json:"status,omitempty"`
	Stale  string       `json:"stale,omitempty"` // why the holder looks gone; empty when live
}

// Row is one checkout with its holders or reservation.
type Row struct {
	Reserved *store.Reservation `json:"reserved,omitempty"`
	Path     string             `json:"path"`
	Branch   string             `json:"branch,omitempty"`
	Holders  []Holder           `json:"holders,omitempty"`
	Dirty    bool               `json:"dirty"`
	Lapsed   bool               `json:"reservation_lapsed,omitempty"` // Reserved.Until has passed
}

// List answers the git checkouts directly under root, without asking git anything.
func List(root string) ([]Dir, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", root, err)
	}

	root, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", abs, err)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", root, err)
	}

	var dirs []Dir

	for _, e := range entries {
		p := filepath.Join(root, e.Name())
		if _, err := os.Stat(filepath.Join(p, ".git")); err == nil {
			dirs = append(dirs, Dir{Path: p})
		}
	}

	return dirs, nil
}

// Scan is List plus each checkout's branch and whether it is dirty.
func Scan(ctx context.Context, root string) ([]Dir, error) {
	dirs, err := List(root)
	if err != nil {
		return nil, err
	}

	var wg sync.WaitGroup

	for k := range dirs {
		wg.Add(1)

		go func(d *Dir) {
			defer wg.Done()

			d.Branch = git(ctx, d.Path, "branch", "--show-current")
			if d.Branch == "" {
				d.Branch = "detached"
			}
			d.Dirty = git(ctx, d.Path, "status", "--porcelain") != ""
		}(&dirs[k])
	}

	wg.Wait()

	return dirs, nil
}

// Remotes answers each checkout's normalized origin (github.com/owner/name), "" for one without.
func Remotes(ctx context.Context, dirs []Dir) []string {
	out := make([]string, len(dirs))

	var wg sync.WaitGroup

	for k := range dirs {
		wg.Go(func() {
			if url := git(ctx, dirs[k].Path, "config", "--get", "remote.origin.url"); url != "" {
				out[k] = project.NormalizeRemote(url)
			}
		})
	}

	wg.Wait()

	return out
}

func git(ctx context.Context, dir string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	//nolint:gosec // G204: always the git binary; args are fixed subcommands from this package
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(out))
}

// Join attaches holders and reservations to dirs, and gives reserved paths outside dirs their own rows.
// A claimed issue holds its checkout while in progress or waiting, and a live session holds the one it
// runs in. The idle callback answers why an actor looks gone, or "" when it is live.
func Join(dirs []Dir, claims []store.Issue, sessions []store.Session, reserved []store.Reservation,
	now time.Time, idle func(actor string) string,
) []Row {
	rows := make(map[string]*Row, len(dirs))

	for _, d := range dirs {
		rows[d.Path] = &Row{Path: d.Path, Branch: d.Branch, Dirty: d.Dirty}
	}

	for k := range reserved {
		r := &reserved[k]

		row, ok := rows[r.Path]
		if !ok {
			row = &Row{Path: r.Path}
			rows[r.Path] = row
		}

		row.Reserved = r
		row.Lapsed = lapsed(r.Until, now)
	}

	claimed := map[string]bool{}

	for k := range claims {
		i := &claims[k]
		if row, ok := rows[i.Worktree]; ok && (i.Status == store.StatusInProgress || i.Status == store.StatusWaiting) {
			claimed[i.Worktree+"\x00"+i.Assignee] = true
			row.Holders = append(row.Holders, Holder{
				Actor: i.Assignee, Issue: i.ID, Title: i.Title, Status: i.Status, Since: i.StateSince,
				Stale: idle(i.Assignee),
			})
		}
	}

	for k := range sessions {
		s := &sessions[k]

		row, ok := rows[s.Worktree]
		if !ok || s.EndedAt != nil || claimed[s.Worktree+"\x00"+s.ID] {
			continue
		}

		row.Holders = append(row.Holders, Holder{Actor: s.ID, Since: s.StartedAt, Stale: idle(s.ID)})
	}

	out := make([]Row, 0, len(rows))
	for _, r := range rows {
		sort.Slice(r.Holders, func(a, b int) bool {
			if !r.Holders[a].Since.Equal(r.Holders[b].Since) {
				return r.Holders[a].Since.Before(r.Holders[b].Since)
			}

			return r.Holders[a].Actor < r.Holders[b].Actor
		})
		out = append(out, *r)
	}

	sort.Slice(out, func(a, b int) bool { return out[a].Path < out[b].Path })

	return out
}

// Reserved reports whether path is set aside by a reservation that has not lapsed. Reservations
// keep the path with symlinks resolved, so path is resolved too.
func Reserved(path string, reserved []store.Reservation, now time.Time) bool {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r
	}

	for k := range reserved {
		if reserved[k].Path == path && !lapsed(reserved[k].Until, now) {
			return true
		}
	}

	return false
}

func lapsed(until string, now time.Time) bool {
	end, ok := plan.DueEnd(until)

	return ok && now.After(end)
}

// Conflict answers why actor may not claim the checkout in row, or "" when it may.
// A lapsed reservation and a holder that looks gone do not block.
func Conflict(row *Row, actor string) string {
	if r := row.Reserved; r != nil && !row.Lapsed && r.Person != actor && "user:"+r.Person != actor {
		why := "reserved for " + r.Person
		if r.Reason != "" {
			why += " (" + r.Reason + ")"
		}

		if r.Until != "" {
			why += " until " + r.Until
		}

		return why
	}

	for k := range row.Holders {
		h := &row.Holders[k]
		if h.Actor == actor || h.Stale != "" {
			continue
		}

		why := "held by " + h.Actor
		if h.Issue != "" {
			why += " for " + h.Issue
		}

		return why + " since " + h.Since.Local().Format("Jan 2 15:04") //nolint:gosmopolitan // shown to the user
	}

	return ""
}
