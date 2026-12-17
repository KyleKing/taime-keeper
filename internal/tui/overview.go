package tui

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/kyleking/aragonite/tui/glyph"
	"github.com/kyleking/aragonite/tui/palette"

	"github.com/kyleking/taime-keeper/internal/tui/gantt"
)

const (
	barLabelWidth   = 14
	barMax          = 24
	barMin          = 6
	labelGlyphCells = 2
)

// inboxOverview is the reading pane with nothing selected: how much waits, by kind, and the oldest of it.
func (m *Model) inboxOverview(w, h int) []string {
	sk := &m.st.skin
	n := counts(m.items)
	peak := 1

	for _, c := range n {
		peak = max(peak, c)
	}

	bw := max(min(w-barLabelWidth-6, barMax), barMin) //nolint:mnd // the count and its gutters
	out := []string{sk.Rule("Needs you", strconv.Itoa(len(m.items)), w), ""}

	for k := range kindCount {
		filled := (n[k]*bw + peak - 1) / peak
		label := fmt.Sprintf("%s %-*s", kindGlyphs[k], barLabelWidth-labelGlyphCells, kindNames[k])

		count := sk.Body.Render(fmt.Sprintf("%2d", n[k]))
		out = append(out, sk.Body.Render(label)+" "+m.bar(filled, bw, sk.Accent)+" "+count)
	}

	if it := oldest(m.items); it != nil {
		now := m.snap.Report.Generated
		line := fmt.Sprintf("%s %s · %s", kindGlyphs[it.kind], glyph.Settle(it.title()), ago(now, it.at))
		out = append(out, "", sk.Muted.Render("Oldest"))

		for _, l := range palette.Wrap(line, w) {
			out = append(out, sk.Body.Render(l))
		}
	}

	if room := h - len(out) - 1; room >= chartMin {
		out = append(out, "")
		out = append(out, m.renderChart(gantt.Overview(m.ganttInput()), w, room, chartView{})...)
	}

	return out
}

// bar draws filled of bw cells in face, the rest as track, with the chart's own fill so stacked bars stay apart.
func (m *Model) bar(filled, bw int, face lipgloss.Style) string {
	filled = max(min(filled, bw), 0)

	track := m.st.skin.Hairline.Render(strings.Repeat("─", max(bw-filled, 0)))

	return face.Render(strings.Repeat(gantt.Mark(gantt.KindActive), filled)) + track
}
