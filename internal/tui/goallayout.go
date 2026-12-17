package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/kyleking/taime-keeper/internal/plan"
)

// goalLayout is how the Goals list draws a goal. Both stay on trial until one is chosen in tk-u9ea, which deletes
// the other along with the key that switches them.
type goalLayout int

const (
	layoutTable goalLayout = iota
	layoutTimeline
)

const (
	cellGap       = 2
	meterCells    = 8
	doneCells     = 9
	dueCells      = 6
	etaCells      = 9
	lateCells     = 8
	timelineTitle = 34
	timelineShare = 30
	tickMinCells  = 8
)

// goalCells is a goal's fixed columns: the table's meter, done, due, ETA, and late, or the timeline's done, ETA,
// and late.
func (m *Model) goalCells(g *plan.Goal, today int, layout goalLayout) string {
	sk := &m.st.skin
	now := m.snap.Report.Generated
	done, eta, late := missing, "", ""

	if g.Leaves > 0 {
		done = fmt.Sprintf("%d/%d", g.Closed, g.Leaves)
	}

	if today > 0 {
		done += fmt.Sprintf(" +%d", today)
	}

	finished := g.Leaves > 0 && g.Closed == g.Leaves
	if !finished && !g.ETA.IsZero() {
		eta = etaLabel(now, g.ETA, m.loc)
	}

	lateFace := sk.Warning

	switch {
	case finished:
	case g.Risk == plan.Late:
		late, lateFace = orDefault(overLabel(g.ETA, g.DueEnd), "late"), sk.Error
	case g.Risk == plan.AtRisk:
		late = "at risk"
	}

	cells := []string{cell(sk.Body, done, doneCells), cell(sk.Body, eta, etaCells), cell(lateFace, late, lateCells)}

	if layout == layoutTable {
		due := ""
		if g.Issue.Due != "" {
			due = dueLabel(g.Issue.Due)
		}

		cells = append([]string{m.meter(g)}, cells[0], cell(sk.Subtitle, due, dueCells), cells[1], cells[2])
	}

	return strings.Join(cells, strings.Repeat(" ", cellGap))
}

// goalHeader names the columns goalCells draws, in the same widths.
func goalHeader(layout goalLayout) string {
	names := []string{pad("Done", doneCells), pad("ETA", etaCells), pad("Late", lateCells)}
	if layout == layoutTable {
		names = []string{pad("Done", meterCells+cellGap+doneCells), pad("Due", dueCells), names[1], names[2]}
	}

	return strings.Join(names, strings.Repeat(" ", cellGap))
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}

	return s
}

func cell(face lipgloss.Style, s string, w int) string {
	if s == missing {
		s = ""
	}

	return face.Render(pad(ansi.Truncate(s, w, "…"), w))
}

func pad(s string, w int) string {
	return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
}

// meter is how much of a goal is closed, as a heavy line over a light one.
func (m *Model) meter(g *plan.Goal) string {
	sk := &m.st.skin
	if g.Leaves == 0 {
		return strings.Repeat(" ", meterCells)
	}

	n := min(max(g.Closed*meterCells/g.Leaves, 0), meterCells)

	return sk.Accent.Render(strings.Repeat("━", n)) + sk.Muted.Render(strings.Repeat("─", max(meterCells-n, 0)))
}

// timeline is the window the timeline layout draws every goal's remaining work on: from now to just past the last
// ETA, on the hour.
func (m *Model) timeline() (time.Time, time.Time) {
	now := m.snap.Report.Generated.In(m.loc)
	hi := now.Add(goalsAhead)

	for k := range m.goals {
		hi = maxTime(hi, m.goals[k].goal.ETA.In(m.loc))
	}

	return now, floorTo(hi.Add(time.Hour), time.Hour)
}

// goalBar is a goal's remaining work from now to its ETA, red past its due day, with a tick at the due day and a
// faint dot at each hour label. Done goals draw only the dots.
func (m *Model) goalBar(g *plan.Goal, w int) string {
	lo, hi := m.timeline()
	at := func(t time.Time) int { return int(float64(w) * float64(t.Sub(lo)) / float64(hi.Sub(lo))) }
	bar := barSpan{end: -1, due: -1, w: w, ticks: map[int]bool{}, face: m.st.skin.Accent}

	if !g.ETA.IsZero() && (g.Leaves == 0 || g.Closed < g.Leaves) {
		bar.end = min(max(at(g.ETA), 1), w)
	}

	if !g.DueEnd.IsZero() {
		bar.due = at(g.DueEnd)
	}

	switch {
	case g.Risk == plan.Late && !g.DueEnd.IsZero() && g.DueEnd.Before(lo):
		bar.face = m.st.skin.Error
	case g.Risk == plan.AtRisk:
		bar.face = m.st.skin.Warning
	}

	for _, t := range m.timelineTicks(w) {
		bar.ticks[t.col] = true
	}

	var b strings.Builder
	for c := range w {
		b.WriteString(m.barCell(&bar, c))
	}

	return b.String()
}

// barSpan is where a goal's bar ends and its due day falls, in cells.
type barSpan struct {
	ticks       map[int]bool
	face        lipgloss.Style
	end, due, w int
}

func (m *Model) barCell(b *barSpan, c int) string {
	sk := &m.st.skin

	switch {
	case c == b.due:
		return sk.Warning.Render("┃")
	case c < b.end && b.due >= 0 && c > b.due:
		return sk.Error.Render("━")
	case c < b.end:
		return b.face.Render("━")
	case c == b.w-1 && b.due >= b.w:
		return sk.Subtitle.Render("▸")
	case b.ticks[c]:
		return sk.Muted.Render("·")
	}

	return " "
}

var tickSteps = []time.Duration{time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

type tick struct {
	label string
	col   int
}

// timelineTicks labels the timeline every hour, or every few, so labels stay tickMinCells apart.
func (m *Model) timelineTicks(w int) []tick {
	lo, hi := m.timeline()
	span := hi.Sub(lo)

	step := time.Hour
	for _, s := range tickSteps {
		step = s
		if float64(w)*float64(s)/float64(span) >= tickMinCells {
			break
		}
	}

	out := []tick{{label: "now", col: 0}}

	for t := floorTo(lo, step).Add(step); t.Before(hi); t = t.Add(step) {
		col := int(float64(w) * float64(t.Sub(lo)) / float64(span))
		if col < tickMinCells/2 {
			continue
		}

		label := t.Format("15:04")
		if t.Hour() == 0 {
			label = t.Format("Mon 02")
		}

		out = append(out, tick{label: label, col: col})
	}

	return out
}

// timelineAxis writes each tick's label starting at its column, dropping one that would run into the last.
func (m *Model) timelineAxis(w int) string {
	line := []rune(strings.Repeat(" ", w))
	next := 0

	for _, t := range m.timelineTicks(w) {
		if t.col < next || t.col+len(t.label) > w {
			continue
		}

		copy(line[t.col:], []rune(t.label))
		next = t.col + len(t.label) + 1
	}

	return string(line)
}
