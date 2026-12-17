package tui

import (
	"fmt"
	"slices"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/tui/gantt"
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
var goalCols = []int{8, 5, 10}

func (m *Model) goalRows() []row {
	rows := make([]row, 0, len(m.goals))
	chart := m.inline(func() gantt.Chart { return gantt.Overview(m.ganttInput()) }, m.viewOf(""))

	for k := range m.goals {
		g := &m.goals[k].goal
		progress := missing

		if g.Leaves > 0 {
			progress = fmt.Sprintf("%d/%d", g.Closed, g.Leaves)
		}

		due := missing
		if g.Issue.Due != "" {
			due = "due " + dueLabel(g.Issue.Due)
		}

		mark, face := m.riskMark(g.Risk)
		rows = append(rows, row{
			id: g.Issue.ID, mark: mark, markFace: face, title: g.Issue.Title, depth: g.Depth,
			recede: g.Leaves > 0 && g.Closed == g.Leaves, chart: chart,
			meta: metaLine(goalCols, g.Issue.ID, progress, due),
		})
	}

	return rows
}

// goalsOverview is the pane with no goal selected: the forecast for all of them and the critical path through it.
func (m *Model) goalsOverview(w, h int) []string {
	r := m.snap.Report
	now := r.Generated
	late, atRisk := 0, 0

	for k := range m.goals {
		switch m.goals[k].goal.Risk {
		case plan.Late:
			late++
		case plan.AtRisk:
			atRisk++
		case plan.OnTrack, plan.Unplanned:
		}
	}

	facts := []fact{
		{"ETA", etaLabel(now, r.Forecast.ETA, m.loc)},
		{"Goals", fmt.Sprintf("%d · %d late · %d at risk", len(m.goals), late, atRisk)},
	}

	out := append([]string{m.st.skin.Rule("Forecast", "", w), ""}, m.factLines(facts, w)...)

	if path := r.Forecast.CriticalPath; len(path) > 0 {
		lines := make([]string, 0, len(path))

		for _, id := range path {
			lines = append(lines, fit(m.st.skin.Subtitle.Render(id)+" "+m.st.skin.Body.Render(m.issueName(id)), w))
		}

		out = append(append(out, ""), m.block("Critical path", lines, w)...)
	}

	return out[:min(len(out), h)]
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
