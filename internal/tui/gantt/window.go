package gantt

import (
	"math"
	"slices"
	"time"
)

const (
	focusLookback = day
	focusPad      = 12
	minFocusPad   = 15 * time.Minute
	medianCells   = 4
	nearDueRatio  = 2
	minZoomSpan   = 30 * time.Minute
)

// Window answers the time window Render uses: Options.From and To when set,
// else, when Options.Focus is set and rows hold open leaves, a window fitted to their work,
// else from the earliest start (no further back than Lookback) to the latest
// forecast end or due day, with a margin.
func Window(rows []Row, o Options) (time.Time, time.Time) {
	if !o.From.IsZero() && !o.To.IsZero() {
		return o.From, o.To
	}

	lo, hi, ok := time.Time{}, time.Time{}, false
	if o.Focus {
		lo, hi, ok = focusWindow(rows, o)
	}

	if !ok {
		lo, hi = autoWindow(rows, o)
	}

	if !o.From.IsZero() {
		lo = o.From
	}

	if !o.To.IsZero() {
		hi = o.To
	}

	return lo, hi
}

func autoWindow(rows []Row, o Options) (time.Time, time.Time) {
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

	return lo, hi
}

// focusWindow reaches from just before the open leaves' earliest actual work to their latest forecast end,
// narrowed until the median open leaf spans medianCells, and widened to a due day near its end.
func focusWindow(rows []Row, o Options) (time.Time, time.Time, bool) {
	lo, hi := o.Now, o.Now.Add(minPast)

	var lens []time.Duration

	for k := range rows {
		r := &rows[k]
		if !r.Leaf || r.Done {
			continue
		}

		first, last, started := workExtent(r.Spans)
		if first.IsZero() {
			continue
		}

		lens = append(lens, last.Sub(first))
		hi = maxTime(hi, last)

		if !started.IsZero() {
			lo = minTime(lo, started)
		}
	}

	if len(lens) == 0 {
		return lo, hi, false
	}

	lookback := o.Lookback
	if lookback <= 0 {
		lookback = focusLookback
	}

	lo = maxTime(lo, o.Now.Add(-lookback))
	lo = lo.Add(-max(hi.Sub(lo)/focusPad, minFocusPad))
	lo = minTime(lo, o.Now.Add(-minPast))

	lo, hi = fitMedian(lo, hi, lens, rows, o)

	for k := range rows {
		if d := rows[k].Due; !d.IsZero() && d.After(hi) && d.Before(hi.Add(hi.Sub(lo)/nearDueRatio)) {
			hi = d
		}
	}

	return lo, hi.Add(hi.Sub(lo) / marginDivisor), true
}

func workExtent(spans []Span) (time.Time, time.Time, time.Time) {
	var first, last, started time.Time

	for _, s := range spans {
		if s.Kind == KindEstimate {
			continue
		}

		if first.IsZero() || s.From.Before(first) {
			first = s.From
		}

		last = maxTime(last, s.To)

		if (s.Kind == KindWait || s.Kind == KindActive) && (started.IsZero() || s.From.Before(started)) {
			started = s.From
		}
	}

	return first, last, started
}

func fitMedian(lo, hi time.Time, lens []time.Duration, rows []Row, o Options) (time.Time, time.Time) {
	_, barW := widths(rows, o)
	if barW <= 0 {
		return lo, hi
	}

	slices.Sort(lens)
	maxSpan := lens[len(lens)/2] * time.Duration(barW) / medianCells

	if maxSpan <= 0 || hi.Sub(lo) <= maxSpan {
		return lo, hi
	}

	hi = maxTime(lo.Add(maxSpan), o.Now.Add(minPast))
	lo = minTime(maxTime(lo, hi.Add(-maxSpan)), o.Now.Add(-minPast))

	return lo, hi
}

// Zoom answers the window from..to narrowed by a factor of 2^zoom (a negative zoom widens it) around anchor, which
// keeps its place on screen (the center when anchor lies outside the window), then moved later by shift times the
// width of from..to. It never narrows past minZoomSpan.
func Zoom(from, to, anchor time.Time, zoom int, shift float64) (time.Time, time.Time) {
	span := to.Sub(from)
	frac := 0.5

	if span > 0 && !anchor.Before(from) && !anchor.After(to) {
		frac = float64(anchor.Sub(from)) / float64(span)
	} else {
		anchor = from.Add(span / 2) //nolint:mnd // the midpoint
	}

	next := max(time.Duration(math.Ldexp(float64(span), -zoom)), minZoomSpan)
	start := anchor.Add(-time.Duration(frac * float64(next))).Add(time.Duration(shift * float64(span)))

	return start, start.Add(next)
}
