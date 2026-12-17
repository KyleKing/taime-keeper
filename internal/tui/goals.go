package tui

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/kyleking/aragonite/tui/glyph"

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
var goalCols = []int{8, 14, 10}

func (m *Model) goalRows() []row {
	rows := make([]row, 0, len(m.goals))
	chart := m.inline(m.goalsChart, m.viewOf(""))
	today := m.closedToday()

	for k := range m.goals {
		g := &m.goals[k].goal
		progress := missing

		if g.Leaves > 0 {
			progress = fmt.Sprintf("%d/%d", g.Closed, g.Leaves)
		}

		if n := today(g.Issue.ID); n > 0 {
			progress += fmt.Sprintf(" +%d today", n)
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

// goalsChart is every goal on a window from a working day back to just past the last forecast end, on hour
// boundaries so it holds still between refreshes.
func (m *Model) goalsChart() gantt.Chart {
	c := gantt.Overview(m.ganttInput())
	now := m.snap.Report.Generated.In(m.loc)
	lo := floorTo(now.Add(-goalsLookback), time.Hour)
	hi := maxTime(m.snap.Report.Forecast.ETA.In(m.loc), now.Add(goalsAhead))
	c.From, c.To = lo, floorTo(hi.Add(hi.Sub(lo)/windowMargin+goalsTick), goalsTick)

	return c
}

const (
	goalsLookback = 8 * time.Hour
	goalsAhead    = 2 * time.Hour
	goalsTick     = 3 * time.Hour
)

// closedToday counts, for a goal, the issues at or under it that closed since local midnight.
func (m *Model) closedToday() func(id string) int {
	g := m.snap.Report.Graph
	now := m.snap.Report.Generated.In(m.loc)
	closed := map[string]bool{}

	for k := range m.logEvents {
		if e := &m.logEvents[k]; e.Kind == eventClosed && sameDay(e.TS.In(m.loc), now) {
			closed[e.IssueID] = true
		}
	}

	return func(id string) int {
		n := 0

		for _, d := range g.Descendants(id) {
			if closed[d.ID] {
				n++
			}
		}

		return n
	}
}

// goalsOverview is the pane with no goal selected: each goal off track and what holds it, then the goals in the
// order they land.
func (m *Model) goalsOverview(w, h int) []string {
	var off []*plan.Goal

	for k := range m.goals {
		if g := &m.goals[k].goal; g.Risk == plan.Late || g.Risk == plan.AtRisk {
			off = append(off, g)
		}
	}

	out := []string{m.st.skin.Rule("Off track", strconv.Itoa(len(off)), w), ""}

	for _, g := range off {
		out = append(out, m.offTrack(g, w)...)
	}

	if len(off) == 0 {
		out = append(out, m.st.skin.Subtitle.Render("Every goal is on track."))
	}

	out = append(append(out, ""), m.landing(w)...)

	return out[:min(len(out), h)]
}

const blockersShown = 2

// offTrack is a goal that will miss its due day, how far, and what it waits on: the user, and who holds it.
func (m *Model) offTrack(g *plan.Goal, w int) []string {
	sk := &m.st.skin
	now := m.snap.Report.Generated
	mark, face := m.riskMark(g.Risk)
	state := "at risk"

	if over := overLabel(g.ETA, g.DueEnd); over != "" {
		state = over
	}

	right := sk.Subtitle.Render(state + " · lands " + etaLabel(now, g.ETA, m.loc))
	tw := max(w-ansi.StringWidth(right)-4, 1) //nolint:mnd // the mark, its gap, and the gap before the state
	out := []string{fit(face.Render(mark)+" "+sk.Body.Render(ansi.Truncate(glyph.Settle(g.Issue.Title), tw, "…"))+
		"  "+right, w)}

	under := map[string]bool{g.Issue.ID: true}
	for _, d := range m.snap.Report.Graph.Descendants(g.Issue.ID) {
		under[d.ID] = true
	}

	var waits []string

	for k := range m.items {
		it := &m.items[k]
		if it.kind == kindRisk || it.issue == nil || !under[it.issue.ID] {
			continue
		}

		waits = append(waits, "  "+kindGlyphs[it.kind]+" "+glyph.Settle(it.title())+" · "+ago(now, it.at))
	}

	for k, l := range waits {
		if k == blockersShown {
			out = append(out, sk.Subtitle.Render(fmt.Sprintf("    and %d more waiting on you", len(waits)-k)))

			break
		}

		out = append(out, fit(sk.Warning.Render(ansi.Truncate(l, w, "…")), w))
	}

	if held := m.holders(g.Issue.ID); held != missing {
		out = append(out, fit(sk.Subtitle.Render(ansi.Truncate("  held by "+held, w, "…")), w))
	}

	return append(out, "")
}

// landing lists the open goals by when they finish, soonest first.
func (m *Model) landing(w int) []string {
	sk := &m.st.skin
	now := m.snap.Report.Generated

	var open []*plan.Goal

	for k := range m.goals {
		if g := &m.goals[k].goal; g.Planned() && g.Closed < g.Leaves && !g.ETA.IsZero() {
			open = append(open, g)
		}
	}

	slices.SortStableFunc(open, func(a, b *plan.Goal) int { return a.ETA.Compare(b.ETA) })

	lines := make([]string, 0, len(open))

	for _, g := range open {
		when := fmt.Sprintf("%-11s", etaLabel(now, g.ETA, m.loc))
		lines = append(lines, fit(sk.Subtitle.Render(when)+sk.Body.Render(glyph.Settle(g.Issue.Title)), w))
	}

	return m.block("Lands next", lines, w)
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
