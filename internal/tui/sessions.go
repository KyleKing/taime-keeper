package tui

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/kyleking/aragonite/tui/glyph"

	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/tui/gantt"
)

type sessionState int

// Session states, in the order the list shows them.
const (
	sessLive sessionState = iota
	sessIdle
	sessEnded
	sessStateCount
)

var (
	sessionHeads = [sessStateCount]string{"Live", "Idle", "Ended"}
	sessionMarks = [sessStateCount]string{"●", "○", "·"}
)

const (
	idleGap      = 30 * time.Minute
	minBurst     = 2 * time.Minute
	laneIssues   = 6
	recentEvents = 5
	closedNamed  = 3
)

// sessionNode is one session seen in the window and what it holds now.
type sessionNode struct {
	holds []string
	s     store.Session
	state sessionState
}

// buildSessions lists the sessions live first, then idle, then ended, each group most recently seen first.
func buildSessions(s Snapshot) []sessionNode {
	r := s.Report
	live := map[string]bool{}

	for k := range r.Sessions {
		if r.Sessions[k].EndedAt == nil {
			live[r.Sessions[k].ID] = true
		}
	}

	out := make([]sessionNode, 0, len(s.Sessions))

	for k := range s.Sessions {
		sess := s.Sessions[k]
		state := sessEnded

		switch {
		case live[sess.ID]:
			state = sessLive
		case sess.EndedAt == nil:
			state = sessIdle
		}

		out = append(out, sessionNode{s: sess, state: state, holds: r.Holds[sess.ID]})
	}

	slices.SortStableFunc(out, func(a, b sessionNode) int { return int(a.state) - int(b.state) })

	return out
}

// Column widths of a session row's meta line.
var sessionCols = []int{8, 9, 14}

func (m *Model) sessionRows() []row {
	now := m.snap.Report.Generated
	rows := make([]row, 0, len(m.sessions))
	counts := m.sessionCounts()
	prev := sessStateCount
	chart := m.inline(m.lanes, chartView{})

	for k := range m.sessions {
		n := &m.sessions[k]
		r := row{
			id: n.s.ID, mark: sessionMarks[n.state], markFace: m.sessionFace(n.state), title: sessionTitle(&n.s),
			recede: n.state == sessEnded, chart: chart,
			meta: metaLine(sessionCols, shortActor(n.s.ID), "seen "+ago(now, n.s.LastSeen), holdsNote(n.holds)),
		}

		if n.state != prev {
			r.section, r.note = sessionHeads[n.state], strconv.Itoa(counts[n.state])
		}

		prev = n.state
		rows = append(rows, r)
	}

	return rows
}

func (m *Model) sessionCounts() [sessStateCount]int {
	var n [sessStateCount]int

	for k := range m.sessions {
		n[m.sessions[k].state]++
	}

	return n
}

func (m *Model) sessionFace(s sessionState) lipgloss.Style {
	sk := &m.st.skin

	switch s {
	case sessLive:
		return sk.Accent.Bold(true)
	case sessIdle:
		return sk.Warning
	case sessEnded, sessStateCount:
	}

	return sk.Muted
}

// sessionTitle names the branch and the checkout a session works in.
func sessionTitle(s *store.Session) string {
	dir := path.Base(s.Worktree)

	switch {
	case s.Branch == "" && s.Worktree == "":
		return missing
	case s.Branch == "":
		return dir
	case s.Worktree == "":
		return s.Branch
	}

	return s.Branch + " · " + dir
}

func holdsNote(ids []string) string {
	switch len(ids) {
	case 0:
		return missing
	case 1:
		return "holds " + ids[0]
	}

	return fmt.Sprintf("holds %d issues", len(ids))
}

func (m *Model) selectedSession() *sessionNode {
	if m.tab != tabSessions || m.sel[tabSessions] == "" {
		return nil
	}

	for k := range m.sessions {
		if m.sessions[k].s.ID == m.sel[tabSessions] {
			return &m.sessions[k]
		}
	}

	return nil
}

func (m *Model) sessionsPane(w, h int) []string {
	if n := m.selectedSession(); n != nil {
		return m.sessionDetail(n, w, h)
	}

	return m.sessionsOverview(w, h)
}

// lanes is one lane per listed session across the window.
func (m *Model) lanes() gantt.Chart {
	c := gantt.Chart{Window: m.sessionSpan()}

	for k := range m.sessions {
		c.Rows = append(c.Rows, m.lane(&m.sessions[k], false))
	}

	return c
}

// sessionsOverview is the pane with nothing selected: what the sessions wrote most recently.
func (m *Model) sessionsOverview(w, h int) []string {
	counts := m.sessionCounts()
	note := fmt.Sprintf("%d live · %d idle · %d ended", counts[sessLive], counts[sessIdle], counts[sessEnded])
	out := []string{m.st.skin.Rule("Sessions", note, w), ""}

	var latest []store.Event

	for k := range m.logEvents {
		if e := m.logEvents[k]; e.IssueID != "" && e.Actor != "" {
			latest = append(latest, e)
		}
	}

	ens := entries(latest)
	lines := make([]string, 0, h)

	for k := 0; k < len(ens) && len(lines) < h-len(out)-1; k++ {
		lines = append(lines, m.entryLine(&ens[k], w))
	}

	if len(lines) > 0 {
		out = append(out, m.block("Latest", lines, w)...)
	}

	return out[:min(len(out), h)]
}

// sessionSpan is how far back the earliest listed session started, so its lanes fill the chart, within SessionWindow.
func (m *Model) sessionSpan() time.Duration {
	now := m.snap.Report.Generated
	span := sessionSpanFloor

	for k := range m.sessions {
		span = max(span, now.Sub(m.sessions[k].s.StartedAt))
	}

	return min(span+span/windowMargin, SessionWindow)
}

const sessionSpanFloor = time.Hour

// lane draws a session's events across the window: work as bars, pauses of idleGap or more as the wait fill.
func (m *Model) lane(n *sessionNode, selected bool) gantt.Row {
	now := m.snap.Report.Generated
	evs := m.actorEvents[n.s.ID]
	points := make([]time.Time, 0, len(evs)+2)
	points = append(points, n.s.StartedAt, n.s.LastSeen)

	for k := range evs {
		points = append(points, evs[k].TS)
	}

	return gantt.Row{
		ID: n.s.ID, Label: shortActor(n.s.ID) + " " + n.s.Branch, Selected: selected, Done: n.state == sessEnded,
		Spans: laneSpans(points, now.Add(-SessionWindow), now, n.state == sessIdle),
	}
}

// laneSpans groups points into bursts of work and fills the pauses between them. A trailing pause runs to now.
func laneSpans(points []time.Time, from, now time.Time, trailing bool) []gantt.Span {
	slices.SortFunc(points, func(a, b time.Time) int { return a.Compare(b) })

	var (
		spans []gantt.Span
		start time.Time
		last  time.Time
	)

	flush := func() {
		if start.IsZero() {
			return
		}

		end := minTime(maxTime(last, start.Add(minBurst)), now)
		spans = append(spans, gantt.Span{From: start, To: end, Kind: gantt.KindActive})
	}

	for _, p := range points {
		if p.Before(from) || p.After(now) {
			continue
		}

		if !start.IsZero() && p.Sub(last) > idleGap {
			flush()

			spans = append(spans, gantt.Span{From: last, To: p, Kind: gantt.KindWait})
			start = time.Time{}
		}

		if start.IsZero() {
			start = p
		}

		last = p
	}

	flush()

	if trailing && !last.IsZero() {
		spans = append(spans, gantt.Span{From: last, To: now, Kind: gantt.KindWait})
	}

	return spans
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}

	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}

	return a
}

// sessionChart is a session's lane over one row for each issue it touched in the window.
func (m *Model) sessionChart(n *sessionNode) gantt.Chart {
	now := m.snap.Report.Generated
	g := m.snap.Report.Graph
	c := gantt.Chart{Window: SessionWindow, Rows: []gantt.Row{m.lane(n, true)}}
	touched := map[string][]time.Time{}

	var order []string

	evs := m.actorEvents[n.s.ID]

	for k := range evs {
		e := &evs[k]
		if e.IssueID == "" || g.Issue(e.IssueID) == nil {
			continue
		}

		if _, seen := touched[e.IssueID]; !seen {
			order = append(order, e.IssueID)
		}

		touched[e.IssueID] = append(touched[e.IssueID], e.TS)
	}

	for _, id := range order[:min(len(order), laneIssues)] {
		i := g.Issue(id)
		c.Rows = append(c.Rows, gantt.Row{
			Label: i.Title, Depth: 1, Done: i.Status == store.StatusClosed, Leaf: true,
			Spans: laneSpans(touched[id], now.Add(-SessionWindow), now, false),
		})
	}

	c.Summary = fmt.Sprintf("%s · %s", shortActor(n.s.ID), m.sessionStatus(n))

	return c
}

func (m *Model) sessionStatus(n *sessionNode) string {
	now := m.snap.Report.Generated

	switch n.state {
	case sessLive:
		return "live, seen " + ago(now, n.s.LastSeen) + " ago"
	case sessIdle:
		return "idle, seen " + ago(now, n.s.LastSeen) + " ago"
	case sessEnded, sessStateCount:
	}

	end := n.s.LastSeen
	if n.s.EndedAt != nil {
		end = *n.s.EndedAt
	}

	return "ended " + ago(now, end) + " ago"
}

// sessionDetail is the reading pane for one session: its facts, its own lane, and its latest events.
func (m *Model) sessionDetail(n *sessionNode, w, h int) []string {
	sk := &m.st.skin
	head := sk.Heading.Render(shortActor(n.s.ID)) + " " + sk.Body.Render(glyph.Settle(sessionTitle(&n.s)))
	out := []string{fit(head, w)}
	facts := m.factLines(m.sessionFacts(n), w)
	out = append(out, facts[:min(len(facts), max(h-chartReserve-len(out), minFacts))]...)

	if room := h - len(out) - 1; room >= chartMin {
		chart := m.renderChart(m.sessionChart(n), w, min(room, chartReserve+laneIssues), chartView{})
		out = append(append(out, ""), chart...)
	}

	if block := m.recentEventLines(n.s.ID, w); len(block) > 0 && h-len(out) > len(block) {
		out = append(append(out, ""), block...)
	}

	return out[:min(len(out), h)]
}

func (m *Model) sessionFacts(n *sessionNode) []fact {
	now := m.snap.Report.Generated
	s := &n.s

	return []fact{
		{"Status", m.sessionStatus(n)},
		{"Holds", orMissing(m.titled(n.holds))},
		{"Closed", m.closedBy(n.s.ID)},
		{"Calls", fmt.Sprintf("%d tool, %d work", s.ToolCalls, s.WorkCalls)},
		{"Started", ago(now, s.StartedAt) + " ago"},
		{"Worktree", orMissing(s.Worktree)},
	}
}

// closedBy names the issues the session closed in the window.
func (m *Model) closedBy(actor string) string {
	var ids []string

	evs := m.actorEvents[actor]

	for k := range evs {
		if e := &evs[k]; e.Kind == eventClosed && e.IssueID != "" {
			ids = append(ids, e.IssueID)
		}
	}

	if len(ids) == 0 {
		return missing
	}

	more := ""
	if len(ids) > closedNamed {
		more = fmt.Sprintf(" and %d more", len(ids)-closedNamed)
		ids = ids[len(ids)-closedNamed:]
	}

	return m.titled(ids) + more
}

func (m *Model) recentEventLines(actor string, w int) []string {
	evs := m.actorEvents[actor]
	out := make([]string, 0, recentEvents)

	for k := len(evs) - 1; k >= 0 && len(out) < recentEvents; k-- {
		out = append(out, m.eventLine(&evs[k], w))
	}

	if len(out) == 0 {
		return nil
	}

	return m.block("Recent events", out, w)
}

// eventLine is one event as a single line: its age, kind, and subject.
func (m *Model) eventLine(e *store.Event, w int) string {
	sk := &m.st.skin
	now := m.snap.Report.Generated
	head := fmt.Sprintf("%-4s %-13s ", ago(now, e.TS), e.Kind)

	return fit(sk.Muted.Render(head)+sk.Body.Render(strings.TrimSpace(glyph.Settle(m.eventSubject(e)))), w)
}

// sessionChip is the Sessions tab's count: the sessions seen in the window.
func (m *Model) sessionChip() int { return len(m.sessions) }
