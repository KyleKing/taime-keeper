package tui_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/tui/gantt"
	"github.com/kyleking/taime-keeper/internal/tui/tuitest"
)

const chartWidth = 100

// TestGoalChart_EveryInProgressLeafShowsFill draws the busy plan's launch goal and holds each in-progress leaf to a
// visible fill, which the two-week window of the overview chart reduced to one cell the now line then covered.
func TestGoalChart_EveryInProgressLeafShowsFill(t *testing.T) {
	t.Parallel()

	snap, err := open(t, "busy").src.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	r := snap.Report
	in := gantt.Input{Graph: r.Graph, Forecast: r.Forecast, Now: r.Generated, Events: snap.Events}

	idx := slices.IndexFunc(r.Goals, func(g plan.Goal) bool { return g.Issue.Title == "Launch readiness" })
	if idx < 0 {
		t.Fatal("the busy scenario has no Launch readiness goal")
	}

	chart := gantt.Selected(in, r.Goals[idx].Issue.ID)
	opts := gantt.Options{Width: chartWidth, Now: in.Now, Summary: chart.Summary, Focus: chart.Focus}
	lines := gantt.Render(chart.Rows, opts)

	var b strings.Builder

	for n, l := range lines {
		if w := gantt.TextWidth(l.Text()); w != chartWidth {
			t.Errorf("line %d is %d cells, want %d: %q", n, w, chartWidth, l.Text())
		}

		b.WriteString(l.Text() + "\n")
	}

	const axisLines = 2

	checked := 0

	for _, d := range r.Graph.Descendants(r.Goals[idx].Issue.ID) {
		if !r.Graph.Leaf(d) || d.Status != store.StatusInProgress {
			continue
		}

		k := slices.IndexFunc(chart.Rows, func(row gantt.Row) bool { return row.Label == d.Title })
		if k < 0 {
			t.Fatalf("no row for %q", d.Title)
		}

		checked++

		fills := gantt.Mark(gantt.KindActive) + gantt.Mark(gantt.KindWait) + "▄"
		if !strings.ContainsAny(lines[axisLines+k].Text(), fills) {
			t.Errorf("in-progress leaf %q shows no fill: %q", d.Title, lines[axisLines+k].Text())
		}
	}

	if checked < 3 {
		t.Errorf("checked %d in-progress leaves, want at least 3", checked)
	}

	tuitest.AssertGolden(t, b.String())
}

// axisOf is the reading pane chart's tick labels and ruler, which move with every zoom and scroll.
func axisOf(frame string) string {
	prev := ""

	for l := range strings.SplitSeq(frame, "\n") {
		_, pane, _ := strings.Cut(l, "│")
		if strings.Contains(pane, "┬") {
			return prev + "\n" + pane
		}

		prev = pane
	}

	return ""
}

// TestChart_ZoomsScrollsAndResets steers a goal's chart with the keys the footer names.
func TestChart_ZoomsScrollsAndResets(t *testing.T) {
	t.Parallel()

	f := open(t, "busy")
	base := f.run(t, 140, 40, "2", "j")

	if axisOf(base) == "" {
		t.Fatalf("the goal's chart shows no scale:\n%s", base)
	}

	zoomed := f.run(t, 140, 40, "+")
	if axisOf(zoomed) == axisOf(base) {
		t.Errorf("+ left the axis as it was: %q", axisOf(zoomed))
	}

	scrolled := f.run(t, 140, 40, "l")
	if axisOf(scrolled) == axisOf(zoomed) {
		t.Errorf("l left the axis as it was: %q", axisOf(scrolled))
	}

	if got := f.run(t, 140, 40, "h", "_"); got != base {
		t.Errorf("h then _ should undo l then +:\n%s", got)
	}

	f.run(t, 140, 40, "+", "+", "l", "l")

	if got := f.run(t, 140, 40, "0"); got != base {
		t.Errorf("0 should fit the chart to the open work again:\n%s", got)
	}

	if got := f.run(t, 140, 40, "esc", "1", "+"); !strings.Contains(got, "open the goals chart first") {
		t.Errorf("+ on the inbox should say why it did nothing:\n%s", got)
	}
}

// TestChart_ZoomKeepsNowInView zooms the all-goals chart, whose far due dates pull its center away from today.
func TestChart_ZoomKeepsNowInView(t *testing.T) {
	t.Parallel()

	got := open(t, "busy").run(t, 140, 40, "2", "+", "+")
	marks := gantt.Mark(gantt.KindActive) + gantt.Mark(gantt.KindWait) + gantt.Mark(gantt.KindForecastActive)
	if !strings.ContainsAny(got, marks) {
		t.Errorf("zooming in scrolled the work off the chart:\n%s", got)
	}
}
