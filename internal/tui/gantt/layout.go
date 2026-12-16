package gantt

import (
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
	glyphActive         = '█'
	glyphAxis           = '─'
	glyphDue            = '▲'
	glyphDone           = '✓'
	glyphEstimate       = '▀'
	glyphForecastActive = '░'
	glyphForecastWait   = '·'
	glyphNow            = '┊'
	glyphOverrun        = '▄'
	glyphSelected       = '▌'
	glyphTick           = '|' // framecheck reads ┬ as a tee that joins nothing; restore ┬ once it accepts ruler ticks
	glyphWait           = '▒'
)

// Run is a stretch of text with one style. Critical marks the critical path
// and Over marks time spent past the estimate.
type Run struct {
	Text     string
	Class    Class
	Critical bool
	Over     bool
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
	LabelWidth int           // cells for labels; 0 fits the longest label, at most a third of Width
	Lookback   time.Duration // furthest the automatic window reaches back; 0 is 7 days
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

// Window answers the time window Render uses: Options.From and To when set,
// else from the earliest start (no further back than Lookback) to the latest
// forecast end or due day, with a margin.
func Window(rows []Row, o Options) (time.Time, time.Time) {
	if !o.From.IsZero() && !o.To.IsZero() {
		return o.From, o.To
	}

	lo, hi := o.Now, o.Now.Add(minPast)

	for k := range rows {
		for _, s := range rows[k].Spans {
			if s.Kind == KindWait || s.Kind == KindActive || s.Kind == KindEstimate {
				lo = minTime(lo, s.From)
			}

			hi = maxTime(hi, s.To)
		}

		hi = maxTime(hi, rows[k].Due)
	}

	lookback := o.Lookback
	if lookback <= 0 {
		lookback = defaultLookbck
	}

	lo = maxTime(lo, o.Now.Add(-lookback))
	lo = minTime(lo, o.Now.Add(-max(hi.Sub(o.Now)/pastDivisor, minPast)))
	hi = hi.Add(hi.Sub(lo) / marginDivisor)

	if !o.From.IsZero() {
		lo = o.From
	}

	if !o.To.IsZero() {
		hi = o.To
	}

	return lo, hi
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

type frame struct {
	from, to time.Time
	labelW   int
	barW     int
	width    int
}

func newFrame(rows []Row, o Options) frame {
	f := frame{width: max(o.Width, 0)}
	f.from, f.to = Window(rows, o)

	labelW := o.LabelWidth
	if labelW <= 0 {
		for k := range rows {
			labelW = max(labelW, rows[k].Depth*indentCells+TextWidth(rows[k].Label))
		}

		labelW = min(labelW, f.width/3) //nolint:mnd // labels take at most a third
	}

	f.labelW = max(min(labelW, f.width-markerCells-2-minBar), 0)
	f.barW = max(f.width-f.gutter(), 0)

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
		cells[c] = cell{r: glyphNow, class: ClassNow}
	}

	if !r.Due.IsZero() {
		if c := f.col(r.Due.Add(-time.Minute)); c >= 0 && c < len(cells) {
			cells[c] = cell{r: glyphDue, class: ClassDue}
		}
	}

	return cells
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

func sameStyle(r *Run, class Class, critical, over bool) bool {
	return r.Class == class && r.Critical == critical && r.Over == over
}

func mergeCells(cells []cell, critical bool) []Run {
	var runs []Run

	for _, c := range cells {
		crit := critical && c.class != ClassNow && c.class != ClassDue && c.class != ClassPlain

		if n := len(runs); n > 0 && sameStyle(&runs[n-1], c.class, crit, c.over) {
			runs[n-1].Text += string(c.r)

			continue
		}

		runs = append(runs, Run{Text: string(c.r), Class: c.class, Critical: crit, Over: c.over})
	}

	return runs
}

func axisLines(f frame, now time.Time) []Line {
	labels := make([]rune, f.barW)
	ruler := make([]rune, f.barW)

	for k := range labels {
		labels[k], ruler[k] = ' ', glyphAxis
	}

	for _, t := range ticks(f.from, f.to, f.barW) {
		ruler[t.col] = glyphTick

		copy(labels[t.col:], []rune(t.label))
	}

	nowCol := f.col(now)

	return []Line{
		{Runs: []Run{{Text: spaces(f.gutter())}, {Text: string(labels), Class: ClassAxis}}},
		{Runs: append([]Run{{Text: strings.Repeat(string(glyphAxis), f.gutter()), Class: ClassAxis}},
			rulerRuns(ruler, nowCol)...)},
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
