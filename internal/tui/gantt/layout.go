package gantt

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Class is the semantic style of a run. Callers map each class to a style;
// the glyphs alone carry every distinction when they map none.
type Class string

// Classes of a run.
const (
	ClassActive         Class = "active"
	ClassAtRisk         Class = "at-risk"
	ClassAxis           Class = "axis"
	ClassCritical       Class = "critical"
	ClassDone           Class = "done"
	ClassDue            Class = "due"
	ClassEdge           Class = "edge"
	ClassEstimate       Class = "estimate"
	ClassForecastActive Class = "forecast-active"
	ClassForecastWait   Class = "forecast-wait"
	ClassLabel          Class = "label"
	ClassLate           Class = "late"
	ClassNow            Class = "now"
	ClassPlain          Class = ""
	ClassSelected       Class = "selected"
	ClassSummary        Class = "summary"
	ClassUnestimated    Class = "unestimated"
	ClassWait           Class = "wait"
)

// Glyphs. Each fill kind has its own shape so the chart reads without color.
const (
	glyphActive         = '▆'
	glyphAxis           = '─'
	glyphDue            = '▲'
	glyphDone           = '✓'
	glyphEdgeLeft       = '◂'
	glyphEdgeRight      = '▸'
	glyphEstimate       = '▀'
	glyphForecastActive = '░'
	glyphForecastWait   = '·'
	glyphNow            = '┊'
	glyphOverrun        = '▄'
	glyphSelected       = '▌'
	glyphTick           = '┬'
	glyphWait           = '━'
)

// Run is a stretch of text with one style. Critical marks the critical path,
// Over marks time spent past the estimate, and Now marks a filled cell that holds the current time.
type Run struct {
	Text     string
	Class    Class
	Critical bool
	Over     bool
	Now      bool
}

// Line is one rendered row of exactly the requested width.
type Line struct{ Runs []Run }

// Text answers the line without styling.
func (l Line) Text() string {
	var b strings.Builder
	for _, r := range l.Runs {
		b.WriteString(r.Text)
	}

	return b.String()
}

// Options controls Render. Zero values pick defaults.
type Options struct {
	Now        time.Time
	From       time.Time     // left edge of the time window; with To, fixes it for scroll and zoom
	To         time.Time     // right edge of the time window
	Summary    string        // a last line, cut to the width
	Width      int           // display cells per line
	LabelWidth int           // cells for labels; 0 fits the longest label, at most two fifths of Width
	Lookback   time.Duration // furthest the automatic window reaches back; 0 is 7 days, or 1 day when Focus is set
	Focus      bool          // fit the window to the open leaves' work instead of every row
}

const (
	markerCells    = 3
	minBar         = 12
	defaultLookbck = 7 * day
	minPast        = time.Hour
	indentCells    = 2
	pastDivisor    = 6
	marginDivisor  = 20
	epsilon        = 1e-9
)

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

type frame struct {
	from, to time.Time
	labelW   int
	barW     int
	width    int
}

func widths(rows []Row, o Options) (int, int) {
	width := max(o.Width, 0)

	labelW := o.LabelWidth
	if labelW <= 0 {
		for k := range rows {
			labelW = max(labelW, rows[k].Depth*indentCells+TextWidth(rows[k].Label))
		}

		labelW = min(labelW, width*2/5) //nolint:mnd // labels take at most two fifths
	}

	labelW = max(min(labelW, width-markerCells-2-minBar), 0)

	return labelW, max(width-(markerCells+1+labelW+1), 0)
}

func newFrame(rows []Row, o Options) frame {
	f := frame{width: max(o.Width, 0)}
	f.labelW, f.barW = widths(rows, o)
	f.from, f.to = Window(rows, o)

	return f
}

func (f frame) col(t time.Time) int {
	span := f.to.Sub(f.from)
	if span <= 0 {
		return 0
	}

	return int(math.Floor(float64(t.Sub(f.from)) / float64(span) * float64(f.barW)))
}

func (f frame) gutter() int { return markerCells + 1 + f.labelW + 1 }

// Render answers an axis (tick labels, then a ruler) and one line per row,
// each exactly Options.Width cells, plus Options.Summary when set.
func Render(rows []Row, o Options) []Line {
	f := newFrame(rows, o)
	lines := slices.Clone(axisLines(f, o.Now))

	for k := range rows {
		lines = append(lines, rowLine(&rows[k], f, o.Now))
	}

	if o.Summary != "" {
		lines = append(lines, Line{Runs: []Run{{Text: fitText(o.Summary, f.width), Class: ClassSummary}}})
	}

	for k := range lines {
		lines[k] = clip(lines[k], f.width)
	}

	return lines
}

func clip(l Line, w int) Line {
	var out []Run

	for _, r := range l.Runs {
		if w <= 0 {
			break
		}

		if TextWidth(r.Text) > w {
			r.Text = cutText(r.Text, w)
		}

		w -= TextWidth(r.Text)
		out = append(out, r)
	}

	return Line{Runs: out}
}

type cell struct {
	class Class
	r     rune
	over  bool
	now   bool
}

func rowLine(r *Row, f frame, now time.Time) Line {
	runs := markerRuns(r)
	runs = append(runs, Run{Text: " "}, labelRun(r, f.labelW), Run{Text: " "})

	runs = append(runs, mergeCells(barCells(r, f, now), r.Critical)...)

	return Line{Runs: runs}
}

func markerRuns(r *Row) []Run {
	sel, state := Run{Text: " "}, Run{Text: " "}
	crit := Run{Text: " "}

	if r.Selected {
		sel = Run{Text: string(glyphSelected), Class: ClassSelected}
	}

	if r.Critical {
		crit = Run{Text: ">", Class: ClassCritical, Critical: true}
	}

	switch {
	case r.Late:
		state = Run{Text: "!", Class: ClassLate}
	case r.AtRisk:
		state = Run{Text: "!", Class: ClassAtRisk}
	case r.Done:
		state = Run{Text: string(glyphDone), Class: ClassDone}
	case r.Unestimated:
		state = Run{Text: "?", Class: ClassUnestimated}
	}

	return []Run{sel, crit, state}
}

func labelRun(r *Row, w int) Run {
	class := ClassLabel
	if r.Selected {
		class = ClassSelected
	}

	return Run{
		Text:     fitText(spaces(r.Depth*indentCells)+cleanText(r.Label), w),
		Class:    class,
		Critical: r.Critical,
	}
}

func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		if cellWidth(r) == 0 {
			return -1
		}

		return r
	}, s)
}

// Mark is the glyph a fill kind draws with, for text that names it.
func Mark(k Kind) string {
	r, _ := fillGlyph(k)

	return string(r)
}

func fillGlyph(k Kind) (rune, Class) {
	switch k {
	case KindActive:
		return glyphActive, ClassActive
	case KindWait:
		return glyphWait, ClassWait
	case KindForecastActive:
		return glyphForecastActive, ClassForecastActive
	case KindForecastWait:
		return glyphForecastWait, ClassForecastWait
	case KindEstimate:
		return glyphEstimate, ClassEstimate
	}

	return ' ', ClassPlain
}

func barCells(r *Row, f frame, now time.Time) []cell {
	cells := make([]cell, f.barW)
	for k := range cells {
		cells[k] = cell{r: ' '}
	}

	spans := slices.Clone(r.Spans)
	slices.SortStableFunc(spans, func(a, b Span) int { return int(a.Kind) - int(b.Kind) })

	var estEnd time.Time

	for _, s := range spans {
		if s.Kind == KindEstimate {
			estEnd = s.To
		}
	}

	for _, s := range spans {
		paint(cells, f, s, estEnd)
	}

	if c := f.col(now); c >= 0 && c < len(cells) {
		if cells[c].r == ' ' {
			cells[c] = cell{r: glyphNow, class: ClassNow}
		} else {
			cells[c].now = true
		}
	}

	if !r.Due.IsZero() {
		if c := f.col(r.Due.Add(-time.Minute)); c >= 0 && c < len(cells) {
			cells[c] = cell{r: glyphDue, class: ClassDue}
		}
	}

	markEdges(cells, r, f)

	return cells
}

// markEdges flags work that lies wholly outside the window at the edge it lies beyond.
func markEdges(cells []cell, r *Row, f frame) {
	if len(cells) < 2 { //nolint:mnd // one cell for each edge
		return
	}

	var before, after, dueBefore, dueAfter bool

	for _, s := range r.Spans {
		if s.Kind == KindEstimate {
			continue
		}

		before = before || !s.To.After(f.from)
		after = after || !s.From.Before(f.to)
	}

	if !r.Due.IsZero() {
		end := r.Due.Add(-time.Minute)
		dueBefore, dueAfter = end.Before(f.from), !end.Before(f.to)
	}

	if (before && !r.Done) || dueBefore {
		cells[0] = cell{r: glyphEdgeLeft, class: edgeClass(dueBefore)}
	}

	if after || dueAfter {
		cells[len(cells)-1] = cell{r: glyphEdgeRight, class: edgeClass(dueAfter)}
	}
}

func edgeClass(due bool) Class {
	if due {
		return ClassDue
	}

	return ClassEdge
}

func paint(cells []cell, f frame, s Span, estEnd time.Time) {
	if !s.To.After(f.from) || !s.From.Before(f.to) {
		return
	}

	glyph, class := fillGlyph(s.Kind)
	c0 := max(f.col(maxTime(s.From, f.from)), 0)
	c1 := min(max(f.ceilCol(minTime(s.To, f.to)), c0+1), len(cells))

	for c := c0; c < c1; c++ {
		over := s.Kind != KindEstimate && !estEnd.IsZero() && !f.colStart(c).Before(estEnd)
		g := glyph

		if over && s.Kind == KindActive {
			g = glyphOverrun
		}

		cells[c] = cell{r: g, class: class, over: over}
	}
}

func (f frame) ceilCol(t time.Time) int {
	span := f.to.Sub(f.from)
	if span <= 0 {
		return 0
	}

	return int(math.Ceil(float64(t.Sub(f.from))/float64(span)*float64(f.barW) - epsilon))
}

func (f frame) colStart(c int) time.Time {
	return f.from.Add(time.Duration(float64(f.to.Sub(f.from)) * float64(c) / float64(f.barW)))
}

func sameStyle(r *Run, c cell, critical bool) bool {
	return r.Class == c.class && r.Critical == critical && r.Over == c.over && r.Now == c.now
}

func mergeCells(cells []cell, critical bool) []Run {
	var runs []Run

	for _, c := range cells {
		crit := critical && c.class != ClassNow && c.class != ClassDue && c.class != ClassPlain

		if n := len(runs); n > 0 && sameStyle(&runs[n-1], c, crit) {
			runs[n-1].Text += string(c.r)

			continue
		}

		runs = append(runs, Run{Text: string(c.r), Class: c.class, Critical: crit, Over: c.over, Now: c.now})
	}

	return runs
}

func axisLines(f frame, now time.Time) []Line {
	labels := make([]rune, f.barW)
	ruler := make([]rune, f.barW)

	for k := range labels {
		labels[k], ruler[k] = ' ', glyphAxis
	}

	nowCol := f.col(now)

	for _, t := range ticks(f.from, f.to, f.barW) {
		if t.col < f.barW-1 && abs(t.col-nowCol) > 1 {
			ruler[t.col] = glyphTick
		}

		copy(labels[t.col:], []rune(t.label))
	}

	return []Line{
		{Runs: []Run{
			{Text: fitText(spaces(markerCells+1)+f.scale(), f.gutter()), Class: ClassAxis},
			{Text: string(labels), Class: ClassAxis},
		}},
		{Runs: append([]Run{{Text: strings.Repeat(string(glyphAxis), f.gutter()), Class: ClassAxis}},
			rulerRuns(ruler, nowCol)...)},
	}
}

// scale says how much time one bar cell holds.
func (f frame) scale() string {
	if f.barW <= 0 {
		return ""
	}

	return cellSpan(f.to.Sub(f.from)/time.Duration(f.barW)) + "/cell"
}

func cellSpan(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", max(int(d.Round(time.Minute)/time.Minute), 1))
	case d < day:
		if m := int(d.Round(time.Minute)/time.Minute) % 60; m != 0 { //nolint:mnd // minutes in an hour
			return fmt.Sprintf("%dh%02dm", int(d/time.Hour), m)
		}

		return fmt.Sprintf("%dh", int(d.Round(time.Minute)/time.Hour))
	default:
		return fmt.Sprintf("%.1fd", float64(d)/float64(day))
	}
}

func rulerRuns(ruler []rune, nowCol int) []Run {
	cells := make([]cell, len(ruler))
	for k, r := range ruler {
		cells[k] = cell{r: r, class: ClassAxis}
	}

	if nowCol >= 0 && nowCol < len(cells) {
		cells[nowCol] = cell{r: glyphNow, class: ClassNow}
	}

	return mergeCells(cells, false)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}

	return n
}

// Legend names each mark the chart draws, one entry of runs per mark, styled like the chart's own.
func Legend() [][]Run {
	keys := []struct {
		name string
		run  Run
	}{
		{"critical path", Run{Text: string(glyphActive), Class: ClassActive, Critical: true}},
		{"active", Run{Text: string(glyphActive), Class: ClassActive}},
		{"waiting", Run{Text: string(glyphWait), Class: ClassWait}},
		{"forecast", Run{Text: string(glyphForecastActive), Class: ClassForecastActive}},
		{"estimate", Run{Text: string(glyphEstimate), Class: ClassEstimate}},
		{"due", Run{Text: string(glyphDue), Class: ClassDue}},
		{"now", Run{Text: string(glyphNow), Class: ClassNow}},
	}

	out := make([][]Run, len(keys))
	for k, key := range keys {
		out[k] = []Run{key.run, {Text: " " + key.name, Class: ClassSummary}}
	}

	return out
}
