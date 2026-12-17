package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/kyleking/aragonite/tui/coach"
	"github.com/kyleking/aragonite/tui/empty"
	"github.com/kyleking/aragonite/tui/frame"
	"github.com/kyleking/aragonite/tui/keyhint"
	"github.com/kyleking/aragonite/tui/split"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/report"
	"github.com/kyleking/taime-keeper/internal/tui/gantt"
)

const (
	minWidth  = 60
	minHeight = 14
)

// listSpec places the reading pane beside the list from 100 columns, and beneath it once opened below that.
// The list grows with the terminal so wide screens keep each title on one line, and grows further on a tab whose
// rows carry bars.
func listSpec(width int, t tabID) split.Spec {
	share, most := listShare, listMax

	switch t {
	case tabGoals, tabSessions:
		share, most = chartListShare, chartListMax
	case tabLog:
		share, most = logListShare, logListMax
	case tabInbox, tabWork, tabCount:
	}

	return split.Spec{
		SideMin: sideMin, MainMax: max(listMin, min(width*share/percent, most)), MinWidth: minWidth,
		MinHeight: minHeight, BelowPercent: belowPercent, Pad: rulePad,
	}
}

const (
	sideMin        = 100
	listMin        = 48
	listMax        = 88
	listShare      = 40
	chartListMax   = 150
	chartListShare = 62
	logListMax     = 110
	logListShare   = 58
	percent        = 100
	belowPercent   = 50
	rulePad        = 1
	ruleCells      = 1
	ruleSides      = 2
	ownerRepo      = 2
)

type geometry struct {
	place   split.Placement
	mainW   int
	mainH   int
	detailW int
	rows    int
}

func (m *Model) geometry() geometry { return m.geometryOf(m.tab) }

func (m *Model) geometryOf(t tabID) geometry {
	rows := frame.Rows(frame.Frame{Strip: true}, m.height)
	spec := listSpec(m.width, t)
	p := spec.Place(m.width, rows, m.open)
	g := geometry{place: p, rows: rows, mainW: spec.MainWidth(p, m.width), detailW: m.width}

	switch p {
	case split.Side:
		g.mainH, g.detailW = rows, m.width-g.mainW-ruleCells-ruleSides*rulePad
	case split.Below:
		g.mainH = rows - spec.DetailHeight(p, rows)
	case split.None:
		g.mainH = rows
	}

	return g
}

// settle scrolls each list so its cursor row is on screen, after anything that moved it or resized the screen.
func (m *Model) settle() {
	if m.snap == nil || m.width == 0 {
		return
	}

	for t := range tabCount {
		g := m.geometryOf(t)
		rows := m.rows(t)
		m.off[t] = reveal(rows, m.idx[t], m.off[t], g.mainW, m.listRows(t, g.mainH))

		if m.sel[t] == "" {
			m.off[t] = max(min(m.off[t], len(rows)-1), 0)
		}
	}
}

// listRows is the lines a tab's list has, less the filter prompt above the Log list or the axis above bars.
func (m *Model) listRows(t tabID, h int) int {
	if t == tabLog && m.logf.on() {
		return h - 1
	}

	if t == tabGoals || slices.ContainsFunc(m.rows(t), func(r row) bool { return r.chart != nil }) {
		return h - 1
	}

	return h
}

// View draws the screen.
func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true

	return v
}

func (m *Model) render() string {
	switch {
	case m.width == 0:
		return ""
	case m.width < minWidth || m.height < minHeight:
		return fmt.Sprintf("the terminal is too small: %dx%d is the minimum", minWidth, minHeight)
	}

	f := frame.Frame{
		Title: "tk", Strip: true, Facts: m.facts(), Tabs: m.tabs(), Hints: m.hints(), Status: m.status,
	}
	f.Body = m.body(frame.Rows(f, m.height))

	lines := strings.Split(frame.Render(m.st.skin, f, m.width, m.height), "\n")
	lines = m.pal.Over(lines, m.width)

	if m.welcome.Showing() {
		if coach.WelcomeFits(m.width, m.height) {
			lines = m.welcome.Over(m.st.skin, lines, m.width, m.height)
		} else {
			lines[len(lines)-1] = frame.Lit(m.welcome.Line(m.st.skin, m.width-1), m.width, m.st.skin.Panel)
		}
	}

	return strings.Join(lines, "\n")
}

func (m *Model) tabs() []frame.Tab {
	tabs := make([]frame.Tab, 0, tabCount)
	inbox, alert := m.inboxChip()

	for t := range tabCount {
		tab := frame.Tab{Label: tabNames[t], Active: t == m.tab, Quiet: t != tabInbox}

		switch {
		case m.snap == nil:
		case t == tabInbox && inbox > 0:
			tab.Count, tab.Alert = strconv.Itoa(inbox), alert
		case t == tabGoals && len(m.goals) > 0:
			tab.Count = strconv.Itoa(len(m.goals))
		case t == tabWork && m.workChip() > 0:
			tab.Count = strconv.Itoa(m.workChip())
		case t == tabSessions && m.sessionChip() > 0:
			tab.Count = strconv.Itoa(m.sessionChip())
		case t == tabLog && m.logChip() > 0:
			tab.Count = strconv.Itoa(m.logChip())
		}

		tabs = append(tabs, tab)
	}

	return tabs
}

func (m *Model) facts() []frame.Fact {
	if m.snap == nil {
		return nil
	}

	r := m.snap.Report
	out := []frame.Fact{{Text: projectName(r.Project)}, {Text: fmt.Sprintf("%d live", liveSessions(r))}}

	if r.Forecast.Open > 0 {
		out = append(out, frame.Fact{Text: "ETA " + etaLabel(r.Generated, r.Forecast.ETA, m.loc), Tone: frame.Accent})
	}

	late, atRisk := 0, 0

	for k := range r.AtRisk {
		switch r.AtRisk[k].Risk {
		case plan.Late:
			late++
		case plan.AtRisk:
			atRisk++
		case plan.Unplanned, plan.OnTrack:
		}
	}

	if late > 0 {
		out = append(out, frame.Fact{Text: fmt.Sprintf("%d late", late), Tone: frame.Error})
	}

	if atRisk > 0 {
		out = append(out, frame.Fact{Text: fmt.Sprintf("%d at risk", atRisk), Tone: frame.Warning})
	}

	return out
}

// projectName is the last two segments of a project key: owner/repo.
func projectName(key string) string {
	parts := strings.Split(strings.TrimSuffix(key, "/"), "/")

	return strings.Join(parts[max(len(parts)-ownerRepo, 0):], "/")
}

func liveSessions(r *report.Report) int {
	live := 0

	for k := range r.Sessions {
		if r.Sessions[k].EndedAt == nil {
			live++
		}
	}

	return live
}

func (m *Model) body(rows int) []string {
	if e, ok := m.emptyState(); ok {
		return m.card(e, rows)
	}

	g := m.geometry()
	if m.answer != nil && g.place != split.Side {
		return m.pane(split.None, m.width, rows)
	}

	sel := m.sel[m.tab]
	list := func(w, h int) []string { return m.list(sel, w, h) }
	pane := func(w, h int) []string { return m.pane(g.place, w, h) }

	return listSpec(m.width, m.tab).Render(g.place, m.st.split(), m.width, rows, list, pane)
}

// list draws the tab's rows, under the filter prompt on the Log tab or the time axis of rows that carry bars.
func (m *Model) list(sel string, w, h int) []string {
	rows := m.rows(m.tab)

	if m.tab == tabLog && m.logf.on() {
		return append([]string{m.filterLine(w)}, m.renderList(rows, sel, m.off[m.tab], w, h-1)...)
	}

	if m.tab == tabGoals && len(rows) > 0 {
		return append([]string{m.goalsHead(w)}, m.renderList(rows, sel, m.off[m.tab], w, h-1)...)
	}

	if axis, ok := axisHeader(rows, w); ok {
		return append([]string{axis}, m.renderList(rows, sel, m.off[m.tab], w, h-1)...)
	}

	return m.renderList(rows, sel, m.off[m.tab], w, h)
}

// full answers whether a tab has rows to list.
func (m *Model) full(t tabID) bool {
	switch t {
	case tabInbox:
		return len(m.items) > 0
	case tabGoals:
		return len(m.goals) > 0
	case tabWork:
		return m.workChip() > 0
	case tabSessions:
		return len(m.sessions) > 0
	case tabLog:
		return len(m.logEvents) > 0
	case tabCount:
	}

	return false
}

// nextFull is the first tab after t, wrapping, that has rows, or the Inbox when none does.
func (m *Model) nextFull(t tabID) tabID {
	for k := range tabCount {
		if n := (t + 1 + k) % tabCount; m.full(n) {
			return n
		}
	}

	return tabInbox
}

// emptyHints point an empty tab at the next tab with rows, then quit.
func (m *Model) emptyHints() []keyhint.Hint {
	quit := keyhint.Hint{Key: "q", What: whatQuit}
	if n := m.nextFull(m.tab); n != m.tab && m.full(n) {
		return []keyhint.Hint{{Key: strconv.Itoa(int(n) + 1), What: strings.ToLower(tabNames[n])}, quit}
	}

	return []keyhint.Hint{quit}
}

// emptyState is the card a tab shows in place of its list, when there is none to show.
func (m *Model) emptyState() (empty.Empty, bool) {
	switch {
	case m.snap == nil && m.loadErr:
		return empty.Empty{Title: "Cannot read the plan", Why: m.status}, true
	case m.snap == nil:
		return empty.Empty{Title: "Loading", Why: "Reading the plan."}, true
	case m.tab == tabInbox && len(m.items) == 0:
		return empty.Empty{
			Title: "Nothing needs you", Why: "No questions, waits, fired follow-ups, or goals at risk.",
			Hints: m.emptyHints(),
		}, true
	case m.tab == tabGoals && len(m.goals) == 0:
		return empty.Empty{
			Title: "No goals", Why: "Agents add them with tk create -t milestone.",
			Hints: m.emptyHints(),
		}, true
	case m.tab == tabWork && m.workChip() == 0:
		return empty.Empty{
			Title: "No open work", Why: "Agents add issues with tk create.",
			Hints: m.emptyHints(),
		}, true
	case m.tab == tabSessions && len(m.sessions) == 0:
		return empty.Empty{
			Title: "No sessions", Why: "No Claude Code session has touched this plan in the last day.",
			Hints: m.emptyHints(),
		}, true
	case m.tab == tabLog && len(m.logEvents) == 0:
		return empty.Empty{
			Title: "No events", Why: "Every change to the plan lands here.",
			Hints: m.emptyHints(),
		}, true
	}

	return empty.Empty{}, false
}

func (m *Model) card(e empty.Empty, rows int) []string {
	return empty.Card(m.st.skin, e, m.width, rows)
}

// pane is the reading pane: the overview with nothing selected, else the selected item.
func (m *Model) pane(p split.Placement, w, h int) []string {
	var out []string

	if p == split.Below {
		out = append(out, m.st.skin.Rule("detail", "", w))
	}

	room := h - len(out)

	switch m.tab {
	case tabInbox:
		out = append(out, m.inboxPane(w, room)...)
	case tabGoals:
		out = append(out, m.goalsPane(w, room)...)
	case tabWork:
		out = append(out, m.workPane(w, room)...)
	case tabSessions:
		out = append(out, m.sessionsPane(w, room)...)
	case tabLog:
		out = append(out, m.logPane(w, room)...)
	case tabCount:
	}

	return out
}

func (m *Model) goalsPane(w, h int) []string {
	if g := m.selectedGoal(); g != nil {
		return m.goalDetail(&g.goal, w, h)
	}

	return m.goalsOverview(w, h)
}

func (m *Model) inboxPane(w, h int) []string {
	it := m.selectedItem()
	if it == nil {
		return m.inboxOverview(w, h)
	}

	if m.answer != nil && m.answer.itemID == it.id {
		box := m.answerBox(w)

		return append(m.inboxDetail(it, w, h-len(box)), box...)
	}

	out := m.inboxDetail(it, w, h)

	if it.issue != nil && h-len(out) > chartMin {
		chart := gantt.Selected(m.ganttInput(), it.issue.ID)
		out = append(append(out, ""), m.renderChart(chart, w, h-len(out)-1, chartView{})...)
	}

	return out
}

const (
	chartMin      = 4
	chartShareDiv = 3 // a goal's facts leave its chart at least two thirds of the pane
)

const whatQuit = "quit"

func (m *Model) answerBox(w int) []string {
	a := m.answer
	inner := w - 2 - 2 //nolint:mnd // the card's border and padding

	body := strings.Split(a.field.View(inner), "\n")
	out := m.renderCard("your answer", a.field.Badge(), body, w)

	if msg, _ := a.field.Status(); msg != "" {
		out = append(out, m.st.skin.Warning.Render(msg))
	}

	return out
}
