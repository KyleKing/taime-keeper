package tui

import (
	"fmt"
	"slices"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

// goalNode is one row of the goal tree.
type goalNode struct {
	goal plan.Goal
}

// buildGoals lists the open milestone tree, then any other flagged issue the tree does not hold.
func buildGoals(s Snapshot) []goalNode {
	r := s.Report
	out := make([]goalNode, 0, len(r.Goals))
	seen := map[string]bool{}

	for k := range r.Goals {
		seen[r.Goals[k].Issue.ID] = true
		out = append(out, goalNode{goal: r.Goals[k]})
	}

	for k := range r.AtRisk {
		if g := r.AtRisk[k]; !seen[g.Issue.ID] {
			g.Depth = 0
			out = append(out, goalNode{goal: g})
		}
	}

	return out
}

// Column widths of a goal row's meta line.
var goalCols = []int{8, 5, 6, 13}

func (m *Model) goalRows() []row {
	now := m.snap.Report.Generated
	rows := make([]row, 0, len(m.goals))

	for k := range m.goals {
		g := &m.goals[k].goal
		progress := missing

		if g.Leaves > 0 {
			progress = fmt.Sprintf("%d/%d", g.Closed, g.Leaves)
		}

		eta := missing
		if g.Planned() {
			eta = "ETA " + etaLabel(now, g.ETA, m.loc)
		}

		mark, face := m.riskMark(g.Risk)
		rows = append(rows, row{
			id: g.Issue.ID, mark: mark, markFace: face, title: g.Issue.Title, depth: g.Depth,
			recede: g.Leaves > 0 && g.Closed == g.Leaves,
			meta:   metaLine(goalCols, g.Issue.ID, progress, dueLabel(g.Issue.Due), eta),
		})
	}

	return rows
}

// goalFacts is what a goal's detail says above its timeline.
func (m *Model) goalFacts(g *plan.Goal) []fact {
	r := m.snap.Report
	now := r.Generated
	i := g.Issue

	risk := "on track"
	if g.Risk != plan.OnTrack {
		risk = string(g.Risk)
	}

	if i.Due == "" {
		risk = missing
	}

	eta, progress := missing, missing
	if g.Planned() {
		eta = etaLabel(now, g.ETA, m.loc)
	}

	if g.Leaves > 0 {
		progress = fmt.Sprintf("%d of %d done", g.Closed, g.Leaves)
	}

	return []fact{
		{labelDue, dueLabel(i.Due)},
		{"ETA", eta},
		{"Risk", risk},
		{"Progress", progress},
		{"Critical", m.criticalNote(i.ID)},
		{labelHeld, m.holders(i.ID)},
		{"Handoff", handoffNote(i)},
	}
}

func (m *Model) criticalNote(id string) string {
	r := m.snap.Report
	if slices.Contains(r.Forecast.CriticalPath, id) {
		return "on the critical path"
	}

	for _, d := range r.Graph.Descendants(id) {
		if slices.Contains(r.Forecast.CriticalPath, d.ID) {
			return "critical path runs through " + d.ID
		}
	}

	return "off the critical path"
}

// holders names the sessions holding in-progress work at or under id.
func (m *Model) holders(id string) string {
	g := m.snap.Report.Graph

	var held []string

	for _, i := range append([]*store.Issue{g.Issue(id)}, g.Descendants(id)...) {
		if i.Status != store.StatusInProgress {
			continue
		}

		if h := holder(i) + " " + i.ID; !slices.Contains(held, h) {
			held = append(held, h)
		}
	}

	return orMissing(joinList(held))
}

func handoffNote(i *store.Issue) string {
	if i.Handoff == nil {
		return missing
	}

	if i.Handoff.Next != "" {
		return i.Handoff.Next
	}

	return orMissing(i.Handoff.State)
}
