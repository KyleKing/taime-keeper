package tui

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/kyleking/aragonite/tui/glyph"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/tui/gantt"
)

const (
	similarShown  = 3
	commentsShown = 2
	commentLines  = 2
	chartReserve  = 6
	minFacts      = 3
	scaleDefault  = 2.0
	slowRatio     = 1.25
)

func (m *Model) workPane(w, h int) []string {
	if it := m.selectedWork(); it != nil {
		return m.workDetail(it, w, h)
	}

	return m.workOverview(w, h)
}

// workOverview is the pane with nothing selected: what each section holds, then how far past estimates were off.
func (m *Model) workOverview(w, h int) []string {
	sk := &m.st.skin
	n := m.workCounts()
	peak := slices.Max(n[:])
	bw := max(min(w-barLabelWidth-6, barMax), barMin) //nolint:mnd // the count and its gutters
	out := make([]string, 0, int(secCount)+2)
	out = append(out, sk.Rule("Work", strconv.Itoa(len(m.work)-n[secClosed]), w), "")

	for s := range secCount {
		label := fmt.Sprintf("%s %-*s", workMarks[s], barLabelWidth-labelGlyphCells, shortHead(workHeads[s]))
		filled := (n[s]*bw + max(peak, 1) - 1) / max(peak, 1)

		count := sk.Body.Render(fmt.Sprintf("%2d", n[s]))
		out = append(out, sk.Body.Render(label)+" "+m.bar(filled, bw, m.workFace(s))+" "+count)
	}

	out = append(out, "", sk.Rule("Calibration", "actual ÷ estimate", w))

	out = append(out, m.calibrationLines(w)...)

	return out[:min(h, len(out))]
}

// shortHead fits a section name in the overview's label column.
func shortHead(s string) string {
	switch s {
	case workHeads[secDeferred]:
		return "Deferred"
	case workHeads[secClosed]:
		return "Closed"
	}

	return s
}

type calibrationRow struct {
	label  string
	factor plan.Factor
}

// calibrationLines draws one bar per issue type and wait kind, with the samples each rests on.
func (m *Model) calibrationLines(w int) []string {
	sk := &m.st.skin
	c := &m.snap.Report.Forecast.Calibration

	if c.ActiveN == 0 && c.WaitN == 0 {
		return []string{sk.Muted.Render("No closed issue has an estimate and actual time yet.")}
	}

	groups := []struct {
		head string
		rows []calibrationRow
	}{
		{"Active work", factorRows("all", plan.Factor{Factor: c.ActiveFactor, N: c.ActiveN}, c.ActiveByType)},
		{"Waits", factorRows("all", plan.Factor{Factor: c.WaitFactor, N: c.WaitN}, c.WaitByKind)},
	}

	scale := scaleDefault

	for _, g := range groups {
		for _, r := range g.rows {
			scale = max(scale, r.factor.Factor)
		}
	}

	var out []string

	for _, g := range groups {
		out = append(out, sk.Muted.Render(g.head))

		for _, r := range g.rows {
			out = append(out, m.factorLine(r, scale, w))
		}
	}

	return out
}

func factorRows[K ~string](all string, pooled plan.Factor, by map[K]plan.Factor) []calibrationRow {
	rows := make([]calibrationRow, 0, len(by)+1)
	rows = append(rows, calibrationRow{all, pooled})

	for _, k := range slices.Sorted(maps.Keys(by)) {
		rows = append(rows, calibrationRow{string(k), by[k]})
	}

	return rows
}

func (m *Model) factorLine(r calibrationRow, scale float64, w int) string {
	sk := &m.st.skin
	bw := max(min(w-barLabelWidth-labelGlyphCells-samplesWidth, barMax), barMin)
	filled := int(r.factor.Factor/scale*float64(bw) + 0.5) //nolint:mnd // round to the nearest cell
	face := sk.Body

	if r.factor.N < plan.MinSamples {
		filled = 0
	}

	switch {
	case r.factor.N < plan.MinSamples:
		face = sk.Muted
	case r.factor.Factor >= slowRatio:
		face = sk.Warning
	}

	value := fmt.Sprintf("×%.1f", r.factor.Factor)
	if r.factor.N < plan.MinSamples {
		value = missing
	}

	label := fmt.Sprintf("  %-*s", barLabelWidth-labelGlyphCells, r.label)

	return sk.Body.Render(label) + " " + m.bar(filled, bw, face) + " " +
		face.Render(fmt.Sprintf("%-4s", value)) + sk.Muted.Render(fmt.Sprintf(" n=%d", r.factor.N))
}

const samplesWidth = 12

// workDetail is the reading pane for one issue: its facts, its own estimate against actual, similar closed work,
// and the latest comments.
func (m *Model) workDetail(it *workItem, w, h int) []string {
	sk := &m.st.skin
	i := m.issueFull(it.issue.ID)
	head := sk.Heading.Render(i.ID) + " " + sk.Body.Render(glyph.Settle(i.Title))
	out := []string{fit(head, w)}
	facts := m.factLines(m.workFacts(it, i), w)
	out = append(out, facts[:min(len(facts), max(h-chartReserve-len(out), minFacts))]...)

	if room := h - len(out) - 1; room >= chartMin {
		chart := gantt.Selected(m.ganttInput(), i.ID)
		chart.Summary = m.etaNote(i)
		out = append(append(out, ""), m.renderChart(chart, w, min(room, chartReserve), chartView{})...)
	}

	for _, block := range [][]string{m.similarLines(i, w), m.commentLines(i, w)} {
		if len(block) > 0 && h-len(out) > len(block) {
			out = append(append(out, ""), block...)
		}
	}

	return out[:min(len(out), h)]
}

func (m *Model) workFacts(it *workItem, i *store.Issue) []fact {
	now := m.snap.Report.Generated
	g := m.snap.Report.Graph
	active, wait := i.Elapsed(now)
	facts := []fact{
		{"Status", m.statusNote(it, i)},
		{labelHeld, holder(i)},
		{"Estimate", estimateNote(i)},
		{"Actual", "active " + minText(active) + " · wait " + minText(wait)},
		{labelDue, dueLabel(i.Due)},
	}

	opt := func(label, value string) {
		if value != missing {
			facts = append(facts, fact{label, value})
		}
	}

	opt("Labels", orMissing(joinList(i.Labels)))
	opt("Links", linkNote(i.Links))
	opt("Blocked by", m.titled(g.OpenBlockers(i.ID)))
	opt("Blocks", m.blocks(i.ID))
	opt("From", m.titled([]string{g.DiscoveredFrom(i.ID)}))
	opt("Handoff", handoffNote(i))

	return facts
}

// titled names each id with its title, or missing when there is none.
func (m *Model) titled(ids []string) string {
	g := m.snap.Report.Graph

	var out []string

	for _, id := range ids {
		if o := g.Issue(id); o != nil {
			out = append(out, o.ID+" "+o.Title)
		}
	}

	return orMissing(joinList(out))
}

func (m *Model) statusNote(it *workItem, i *store.Issue) string {
	now := m.snap.Report.Generated
	since := ago(now, i.StateSince)

	switch it.sec {
	case secProgress:
		return "in progress for " + since
	case secWaiting:
		return "waiting on " + orMissing(i.WaitOn) + " for " + since
	case secReady:
		return fmt.Sprintf("ready, priority %d", i.Priority)
	case secBlocked:
		return "blocked " + it.note
	case secDeferred:
		return "deferred: " + it.note
	case secClosed, secCount:
	}

	return "closed " + ago(now, *i.ClosedAt) + " ago: " + orMissing(i.CloseReason)
}

// etaNote is the chart's last line: when the forecast finishes the issue, or nothing once it is closed.
func (m *Model) etaNote(i *store.Issue) string {
	r := m.snap.Report
	if i.Status == store.StatusClosed {
		return ""
	}

	eta := r.Generated.Add(time.Duration(r.Forecast.Finish(i.ID) * float64(time.Minute)))

	return "ETA " + etaLabel(r.Generated, eta, m.loc)
}

func minText(sec int64) string { return plan.FormatMinutes(plan.Minutes(sec)) }

func estimateNote(i *store.Issue) string {
	var parts []string

	if i.EstActiveMin != nil {
		parts = append(parts, plan.FormatMinutes(*i.EstActiveMin)+" active")
	}

	if i.EstWaitMin != nil {
		parts = append(parts, plan.FormatMinutes(*i.EstWaitMin)+" wait")
	}

	if len(parts) == 0 {
		return missing
	}

	note := strings.Join(parts, " + ")
	if i.EstBasis != "" {
		note += " · " + i.EstBasis
	}

	return note
}

func linkNote(links []store.Link) string {
	out := make([]string, 0, len(links))

	for _, l := range links {
		name := l.Title
		if name == "" {
			name = path.Base(l.URL)
		}

		out = append(out, l.Kind+" "+name)
	}

	return orMissing(joinList(out))
}

// block is a muted heading above lines.
func (m *Model) block(head string, lines []string, w int) []string {
	return append([]string{m.st.skin.Rule(head, "", w)}, lines...)
}

func (m *Model) similarLines(i *store.Issue, w int) []string {
	r := m.snap.Report
	sk := &m.st.skin

	var out []string

	similar := r.Graph.Similar(i, r.Graph.Issues, similarShown, r.Generated)

	for k := range similar {
		s := &similar[k]
		if s.Score <= 0 {
			continue
		}

		line := fmt.Sprintf("%s %s", s.ID, glyph.Settle(s.Title))
		took := "est " + minutesText(s.EstActive) + " → " + plan.FormatMinutes(s.ActualActive)
		out = append(out, ansi.Truncate(sk.Body.Render(line)+sk.Muted.Render(" · "+took), w, "…"))
	}

	if len(out) == 0 {
		return nil
	}

	return m.block("Similar closed", out, w)
}

func minutesText(p *int) string {
	if p == nil {
		return missing
	}

	return plan.FormatMinutes(*p)
}

func (m *Model) commentLines(i *store.Issue, w int) []string {
	now := m.snap.Report.Generated
	sk := &m.st.skin
	recent := i.Comments[max(len(i.Comments)-commentsShown, 0):]

	var out []string

	for _, c := range slices.Backward(recent) {
		out = append(out, sk.Muted.Render(shortActor(c.Author)+" · "+ago(now, c.CreatedAt)+" ago"))
		out = append(out, m.bodyLines(strings.TrimSpace(c.Text), w, commentLines)...)
	}

	if len(out) == 0 {
		return nil
	}

	return m.block("Comments", out, w)
}
