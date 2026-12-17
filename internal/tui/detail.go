package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kyleking/aragonite/tui/card"
	"github.com/kyleking/aragonite/tui/glyph"
	"github.com/kyleking/aragonite/tui/palette"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/tui/gantt"
)

const windowMargin = 24 // a fixed window runs this fraction of itself past now

type fact struct{ label, value string }

const (
	labelDue  = "Due"
	labelHeld = "Held by"
	whatInbox = "inbox"
	wordAsked = "asked"
)

const factLabelWidth = 9

func joinList(s []string) string { return strings.Join(s, ", ") }

func (m *Model) riskMark(r plan.Risk) (string, lipgloss.Style) {
	sk := &m.st.skin

	switch r {
	case plan.Late:
		return "!", sk.Error
	case plan.AtRisk:
		return "▲", sk.Warning
	case plan.Unplanned:
		return missing, sk.Muted
	case plan.OnTrack:
	}

	return " ", sk.Muted
}

func (m *Model) kindFace(it *item) lipgloss.Style {
	sk := &m.st.skin

	switch it.kind {
	case kindQuestion:
		return sk.Accent.Bold(true)
	case kindWaiting:
		return sk.Warning
	case kindFollowup:
		return sk.Subtitle
	case kindCount:
	case kindRisk:
	}

	_, face := m.riskMark(it.goal.Risk)

	return face
}

// factLines draws label/value pairs with values wrapped under the value column, leaving out facts with no value.
func (m *Model) factLines(facts []fact, w int) []string {
	sk := &m.st.skin
	vw := max(w-factLabelWidth-1, 1)

	out := make([]string, 0, len(facts))

	for _, f := range facts {
		if f.value == missing || f.value == "" {
			continue
		}

		for k, line := range palette.Wrap(glyph.Settle(f.value), vw) {
			label := strings.Repeat(" ", factLabelWidth)
			if k == 0 {
				label = fmt.Sprintf("%-*s", factLabelWidth, f.label)
			}

			out = append(out, sk.Muted.Render(label)+" "+sk.Body.Render(line))
		}
	}

	return out
}

func (m *Model) bodyLines(text string, w, limit int) []string {
	face := m.st.skin.Body
	lines := palette.Wrap(glyph.Settle(text), w)

	if limit > 0 && len(lines) > limit {
		lines = append(lines[:limit-1], lines[limit-1]+"…")
	}

	out := make([]string, len(lines))
	for k, l := range lines {
		out[k] = face.Render(l)
	}

	return out
}

// renderChart draws a timeline into at most h lines of w cells, its window moved and scaled by v.
func (m *Model) renderChart(c gantt.Chart, w, h int, v chartView) []string {
	if len(c.Rows) == 0 || h < 1 {
		return nil
	}

	in := m.ganttInput()
	o := gantt.Options{Now: in.Now, Summary: c.Summary, Width: w, Focus: c.Focus}
	if c.Window > 0 {
		o.From, o.To = in.Now.Add(-c.Window), in.Now.Add(c.Window/windowMargin)
	}

	from, to := gantt.Window(c.Rows, o)
	from, to = gantt.Zoom(from, to, in.Now, v.zoom, v.shift)
	o.From, o.To = from.In(m.loc), to.In(m.loc)

	lines := gantt.Render(c.Rows, o)
	if len(lines) > h {
		lines = append(lines[:h-1], lines[len(lines)-1])
	}

	out := make([]string, len(lines))

	for k, l := range lines {
		var b strings.Builder

		for _, run := range l.Runs {
			b.WriteString(m.st.ganttFace(run).Render(run.Text))
		}

		out[k] = b.String()
	}

	return out
}

// keyed draws a goal chart in h lines, with the legend beneath it only where no chart row gives way to it.
func (m *Model) keyed(c gantt.Chart, w, h int, v chartView) []string {
	out := m.renderChart(c, w, h, v)

	if legend := m.legend(w); len(out) > 0 && len(out)+1+len(legend) <= h {
		out = append(append(out, ""), legend...)
	}

	return out
}

const legendGap = "  "

// legend wraps the chart's key to w cells.
func (m *Model) legend(w int) []string {
	var out []string

	line, used := "", 0

	for _, entry := range gantt.Legend() {
		var b strings.Builder
		for _, run := range entry {
			b.WriteString(m.st.ganttFace(run).Render(run.Text))
		}

		cell := b.String()
		cw := ansi.StringWidth(cell)

		if used > 0 && used+len(legendGap)+cw > w {
			out, line, used = append(out, line), "", 0
		}

		if used > 0 {
			line, used = line+legendGap, used+len(legendGap)
		}

		line, used = line+cell, used+cw
	}

	return append(out, ansi.Truncate(line, w, ""))
}

func (m *Model) ganttInput() gantt.Input {
	r := m.snap.Report

	return gantt.Input{Graph: r.Graph, Forecast: r.Forecast, Now: r.Generated.In(m.loc), Events: m.snap.Events}
}

// cardTitle is a card's heading: the kind glyph, then what it says.
func cardTitle(glyphs, text string) string { return glyphs + " " + text }

func (m *Model) renderCard(title, note string, body []string, w int) []string {
	return card.Card{Title: title, Note: note, Body: body}.Render(m.st.card(), w)
}

// inboxDetail is the reading pane for one inbox item.
func (m *Model) inboxDetail(it *item, w, h int) []string {
	inner := card.InnerWidth(w)
	now := m.snap.Report.Generated
	limit := max(h-12, 3) //nolint:mnd // leaves room for the facts, the answer field, and the timeline

	var (
		title, note string
		body        []string
		facts       []fact
	)

	switch it.kind {
	case kindQuestion:
		title = cardTitle("?", fmt.Sprintf("question #%d", it.q.ID))
		note = ago(now, it.q.AskedAt) + " ago"
		body = m.bodyLines(it.q.Question, inner, limit)
		facts = m.questionFacts(it)
	case kindWaiting:
		title, note = cardTitle("◷", "waits on you"), ago(now, it.at)
		body = m.issueBody(it.issue, inner, limit)
		facts = m.waitingFacts(it)
	case kindFollowup:
		title, note = cardTitle("↻", "follow-up fired"), it.issue.ID
		body = m.issueBody(it.issue, inner, limit)
		facts = m.followupFacts(it)
	case kindCount:
	case kindRisk:
		title, note = cardTitle("!", string(it.goal.Risk)), it.issue.ID
		body = m.bodyLines(it.issue.Title, inner, limit)
		facts = m.goalFacts(it.goal)
	}

	out := m.renderCard(title, note, body, w)
	lines := m.factLines(facts, w)

	return append(out, lines[:min(len(lines), max(h-len(out), 0))]...)
}

func (m *Model) issueBody(i *store.Issue, w, limit int) []string {
	body := m.bodyLines(i.Title, w, limit)
	if i.Description == "" {
		return body
	}

	return append(append(body, ""), m.bodyLines(i.Description, w, max(limit-len(body)-1, 1))...)
}

func (m *Model) blocks(id string) string {
	g := m.snap.Report.Graph
	blocking := g.Blocking(id)
	out := make([]string, 0, len(blocking))

	for _, b := range blocking {
		out = append(out, b+" "+g.Issue(b).Title)
	}

	return orMissing(joinList(out))
}

func (m *Model) askedBy(actor, at string) string {
	if actor == "" {
		return missing
	}

	who := shortActor(actor)

	for k := range m.snap.Report.Sessions {
		if s := &m.snap.Report.Sessions[k]; s.ID == actor {
			who = strings.TrimSpace(who + " " + s.Branch)
		}
	}

	return who + " · " + at + " ago"
}

func (m *Model) questionFacts(it *item) []fact {
	now := m.snap.Report.Generated
	parks, blocks := missing, missing

	if i := it.issue; i != nil {
		parks = i.ID + " " + i.Title
		if i.Status == store.StatusWaiting && i.WaitOn == store.WaitHuman {
			parks += " (parked, " + ago(now, i.StateSince) + ")"
		}

		blocks = m.blocks(i.ID)
	}

	return []fact{
		{"Parks", parks},
		{"Blocks", blocks},
		{"Asked by", m.askedBy(it.q.AskedBy, ago(now, it.q.AskedAt))},
	}
}

func (m *Model) waitingFacts(it *item) []fact {
	i := it.issue

	return []fact{
		{"Waiting", "on " + i.WaitOn + " for " + ago(m.snap.Report.Generated, it.at)},
		{"Blocks", m.blocks(i.ID)},
		{labelHeld, holder(i)},
		{labelDue, dueLabel(i.Due)},
	}
}

func (m *Model) followupFacts(it *item) []fact {
	g := m.snap.Report.Graph
	from := missing

	if id := g.DiscoveredFrom(it.issue.ID); id != "" {
		from = id + " " + g.Issue(id).Title
	}

	return []fact{
		{"From", from},
		{labelDue, dueLabel(it.issue.Due)},
		{"Created", ago(m.snap.Report.Generated, it.issue.CreatedAt) + " ago"},
	}
}

// goalDetail is the reading pane for one goal: its facts above its own timeline.
func (m *Model) goalDetail(g *plan.Goal, w, h int) []string {
	sk := &m.st.skin
	head := sk.Heading.Render(g.Issue.ID) + " " + sk.Body.Render(glyph.Settle(g.Issue.Title))
	out := []string{fit(head, w)}
	facts := m.factLines(m.goalFacts(g), w)
	out = append(out, facts[:min(len(facts), max(h-max(h-h/chartShareDiv, chartMin)-len(out)-1, 0))]...)
	out = append(out, "")

	chart := gantt.Selected(m.ganttInput(), g.Issue.ID)

	return append(out, m.keyed(chart, w, h-len(out), m.viewOf(g.Issue.ID))...)
}
