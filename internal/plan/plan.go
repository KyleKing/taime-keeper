// Package plan derives views of a project's issues: which are ready or
// blocked, how far each milestone has come, how good past estimates were,
// and when the remaining work should finish. It is pure: callers load issues
// and dependencies from the store and pass them in.
package plan

import (
	"slices"
	"sort"
	"time"

	"github.com/kyleking/taime-keeper/internal/store"
)

// Graph indexes a project's issues and dependencies.
type Graph struct {
	byID     map[string]*store.Issue
	blockers map[string][]string // issue -> issues it is blocked by (blocks edges)
	parent   map[string]string   // child -> parent
	children map[string][]string // parent -> children
	from     map[string]string   // issue -> the issue it was discovered from
	Issues   []store.Issue
}

// NewGraph indexes issues and deps. Dependencies on issues outside the slice
// are ignored.
func NewGraph(issues []store.Issue, deps []store.Dep) *Graph {
	g := &Graph{
		Issues:   issues,
		byID:     make(map[string]*store.Issue, len(issues)),
		blockers: map[string][]string{},
		parent:   map[string]string{},
		children: map[string][]string{},
		from:     map[string]string{},
	}

	for k := range g.Issues {
		g.byID[g.Issues[k].ID] = &g.Issues[k]
	}

	for _, d := range deps {
		if g.byID[d.IssueID] == nil || g.byID[d.DependsOnID] == nil {
			continue
		}

		switch d.Type { //nolint:exhaustive // related does not affect scheduling or follow-ups
		case store.DepDiscoveredFrom:
			g.from[d.IssueID] = d.DependsOnID
		case store.DepBlocks:
			g.blockers[d.IssueID] = append(g.blockers[d.IssueID], d.DependsOnID)
		case store.DepParentChild:
			g.parent[d.IssueID] = d.DependsOnID
			g.children[d.DependsOnID] = append(g.children[d.DependsOnID], d.IssueID)
		}
	}

	return g
}

// Issue answers the issue with id, or nil.
func (g *Graph) Issue(id string) *store.Issue { return g.byID[id] }

// Children answers the direct children of id.
func (g *Graph) Children(id string) []string { return g.children[id] }

// OpenBlockers answers the unfinished issues that directly block id.
func (g *Graph) OpenBlockers(id string) []string {
	var out []string

	for _, b := range g.blockers[id] {
		if g.byID[b].Status != store.StatusClosed {
			out = append(out, b)
		}
	}

	return out
}

// Blocking answers the unfinished issues that id directly blocks.
func (g *Graph) Blocking(id string) []string {
	var out []string

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Status != store.StatusClosed && slices.Contains(g.blockers[i.ID], id) {
			out = append(out, i.ID)
		}
	}

	return out
}

// Blocked reports whether id has an open blocker, itself or through any
// ancestor: a blocked milestone blocks the goals under it, as in beads.
func (g *Graph) Blocked(id string) bool {
	seen := map[string]bool{}

	for cur := id; cur != "" && !seen[cur]; cur = g.parent[cur] {
		seen[cur] = true

		if len(g.OpenBlockers(cur)) > 0 {
			return true
		}
	}

	return false
}

// Ready answers open, unblocked, workable issues: not milestones and not
// parents whose children carry the work. Ordered by priority, then age.
func (g *Graph) Ready() []store.Issue {
	var out []store.Issue

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Status != store.StatusOpen || i.Type == store.TypeMilestone || g.Blocked(i.ID) {
			continue
		}

		if g.hasOpenChildren(i.ID) {
			continue
		}

		out = append(out, *i)
	}

	sortByPriority(out)

	return out
}

func sortByPriority(v []store.Issue) {
	sort.SliceStable(v, func(a, b int) bool {
		if v[a].Priority != v[b].Priority {
			return v[a].Priority < v[b].Priority
		}

		return v[a].CreatedAt.Before(v[b].CreatedAt)
	})
}

func (g *Graph) hasOpenChildren(id string) bool {
	return slices.ContainsFunc(g.children[id], func(c string) bool {
		return g.byID[c].Status != store.StatusClosed
	})
}

// BlockedIssues answers unfinished issues with an open blocker.
func (g *Graph) BlockedIssues() []store.Issue {
	var out []store.Issue

	for k := range g.Issues {
		if i := &g.Issues[k]; i.Status != store.StatusClosed && g.Blocked(i.ID) {
			out = append(out, *i)
		}
	}

	return out
}

// Descendants answers every issue below id in the parent-child tree.
func (g *Graph) Descendants(id string) []*store.Issue {
	var out []*store.Issue

	seen := map[string]bool{id: true}
	stack := slices.Clone(g.children[id])

	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if seen[cur] {
			continue
		}

		seen[cur] = true
		out = append(out, g.byID[cur])
		stack = append(stack, g.children[cur]...)
	}

	return out
}

// Leaf reports whether an issue carries its own work: it is not a milestone
// or a follow-up and has no children. Only leaves count toward totals, so a
// goal and its checkpoints are not double counted.
func (g *Graph) Leaf(i *store.Issue) bool {
	return i.Type != store.TypeMilestone && i.Type != store.TypeFollowup && len(g.children[i.ID]) == 0
}

// Minutes converts seconds to whole minutes, rounding to nearest.
func Minutes(sec int64) int { return int((sec + secPerMin/2) / secPerMin) }

// Ago formats how long before now t was, coarsely.
func Ago(now, t time.Time) string { return FormatMinutes(int(now.Sub(t).Minutes())) }
