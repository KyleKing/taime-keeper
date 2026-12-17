package tui

import (
	"strings"

	"github.com/kyleking/taime-keeper/internal/tui/gantt"
)

// inlineChart draws a chart's bars for the rows of a list, keyed by row id, on one time axis.
type inlineChart struct {
	m     *Model
	chart func() gantt.Chart
	cache map[int]inlineBars
	view  chartView
}

// inlineBars is an inline chart drawn at one width: the axis label line and each row's bar.
type inlineBars struct {
	bars map[string]string
	axis string
}

func (m *Model) inline(chart func() gantt.Chart, v chartView) *inlineChart {
	return &inlineChart{m: m, chart: chart, view: v, cache: map[int]inlineBars{}}
}

// at draws the chart w cells wide, once per width.
func (ic *inlineChart) at(w int) inlineBars {
	if b, ok := ic.cache[w]; ok {
		return b
	}

	c := ic.chart()
	lines := ic.m.chartLines(c, w, ic.view, true)
	b := inlineBars{bars: map[string]string{}}

	if len(lines) > 0 {
		b.axis = lines[0]
	}

	for k := range c.Rows {
		if id := c.Rows[k].ID; id != "" && axisLines+k < len(lines) {
			b.bars[id] = lines[axisLines+k]
		}
	}

	ic.cache[w] = b

	return b
}

// axisLines is the label line and the ruler a chart draws above its rows.
const axisLines = 2

// barWidth is the cells a list w cells wide gives a row's bar, past the mark gutter.
func barWidth(w int) int { return max(w-rowGutter-rowRightPad, 1) }

// axisHeader is the time axis drawn once above a list whose rows hold bars.
func axisHeader(rows []row, w int) (string, bool) {
	for k := range rows {
		if rows[k].chart != nil {
			return fit(strings.Repeat(" ", rowGutter)+rows[k].chart.at(barWidth(w)).axis, w), true
		}
	}

	return "", false
}
