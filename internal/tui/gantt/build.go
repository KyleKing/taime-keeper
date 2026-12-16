package gantt

import (
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

// Input is what a chart is built from. Events are the issues' claimed,
// status, closed, and reopened transitions, in any order.
type Input struct {
	Graph    *plan.Graph
	Forecast *plan.Forecast
	Now      time.Time
	Events   []store.Event
}

type builder struct {
	history  map[string][]store.Event
	critical map[string]bool
	in       Input
}

func newBuilder(in Input) *builder {
	b := &builder{in: in, history: map[string][]store.Event{}, critical: map[string]bool{}}

	for k := range in.Events {
		switch e := in.Events[k]; e.Kind {
		case "claimed", "status", "closed", "reopened":
			b.history[e.IssueID] = append(b.history[e.IssueID], e)
		}
	}

	for _, evs := range b.history {
		sort.SliceStable(evs, func(x, y int) bool {
			if !evs[x].TS.Equal(evs[y].TS) {
				return evs[x].TS.Before(evs[y].TS)
			}

			return evs[x].ID < evs[y].ID
		})
	}

	for _, id := range in.Forecast.CriticalPath {
		b.critical[id] = true
	}

	return b
}

// Overview answers one row per open milestone, nested as plan.Goals orders them.
func Overview(in Input) Chart {
	b := newBuilder(in)
	goals := in.Graph.Goals(in.Forecast)
	c := Chart{}

	late, atRisk := 0, 0

	for k := range goals {
		g := &goals[k]
		c.Rows = append(c.Rows, b.row(g.Issue, g.Depth))

		switch g.Risk {
		case plan.Late:
			late++
		case plan.AtRisk:
			atRisk++
		case plan.Unplanned, plan.OnTrack:
		}
	}

	c.Summary = fmt.Sprintf("%d goals · %d late · %d at risk · %d open · ETA %s", len(goals), late, atRisk,
		in.Forecast.Open, in.stamp(in.Forecast.ETA))

	return c
}

// Selected answers the goal id as the first row, then every descendant nested by depth.
// An unknown id answers an empty chart.
func Selected(in Input, id string) Chart {
	b := newBuilder(in)

	root := in.Graph.Issue(id)
	if root == nil {
		return Chart{}
	}

	top := b.row(root, 0)
	top.Selected = true
	c := Chart{Rows: []Row{top}}

	var walk func(parent string, depth int)

	walk = func(parent string, depth int) {
		for _, cid := range in.Graph.Children(parent) {
			child := in.Graph.Issue(cid)
			if child.Type == store.TypeFollowup {
				continue
			}

			c.Rows = append(c.Rows, b.row(child, depth))
			walk(cid, depth+1)
		}
	}

	walk(id, 1)

	g := in.Graph.Goal(id, in.Forecast)
	c.Summary = fmt.Sprintf("%s · %d/%d done · ETA %s", root.Title, g.Closed, g.Leaves, in.stamp(g.ETA))

	if g.Risk != plan.OnTrack {
		c.Summary += " · " + string(g.Risk)
	}

	return c
}

// stamp formats t in the zone of Input.Now.
func (in Input) stamp(t time.Time) string { return t.In(in.Now.Location()).Format("Mon 02 15:04") }

func (b *builder) row(i *store.Issue, depth int) Row {
	g := b.in.Graph
	goal := g.Goal(i.ID, b.in.Forecast)
	r := Row{
		Label: i.Title, Depth: depth, Done: i.Status == store.StatusClosed, Critical: b.critical[i.ID],
		Late: goal.Risk == plan.Late, AtRisk: goal.Risk == plan.AtRisk,
	}

	if end, ok := plan.DueEnd(i.Due); ok {
		r.Due = end
	}

	if g.Leaf(i) {
		r.Spans = b.leafSpans(i)
		r.Unestimated = b.in.Forecast.Remaining[i.ID].Filled && !r.Done

		return r
	}

	r.Spans = b.rollup(i, goal.ETA)

	for _, d := range g.Descendants(i.ID) {
		r.Critical = r.Critical || b.critical[d.ID]
	}

	return r
}

func (b *builder) leafSpans(i *store.Issue) []Span {
	actual := b.actual(i)
	forecast := b.forecast(i)
	spans := append(slices.Clone(actual), forecast...)

	var start time.Time

	switch {
	case len(actual) > 0:
		start = actual[0].From
	case i.StartedAt != nil:
		start = *i.StartedAt
	case len(forecast) > 0:
		start = forecast[0].From
	default:
		return spans
	}

	if est, ok := estimateSpan(i, start); ok {
		spans = append(spans, est)
	}

	return spans
}

func estimateSpan(i *store.Issue, start time.Time) (Span, bool) {
	total := 0
	if i.EstActiveMin != nil {
		total += *i.EstActiveMin
	}

	if i.EstWaitMin != nil {
		total += *i.EstWaitMin
	}

	if total == 0 {
		return Span{}, false
	}

	return Span{From: start, To: start.Add(time.Duration(total) * time.Minute), Kind: KindEstimate}, true
}

func statusKind(s store.Status) (Kind, bool) {
	switch s {
	case store.StatusInProgress:
		return KindActive, true
	case store.StatusWaiting:
		return KindWait, true
	default:
		return 0, false
	}
}

func (b *builder) actual(i *store.Issue) []Span {
	evs := b.history[i.ID]
	now := b.in.Now

	if len(evs) == 0 {
		kind, ok := statusKind(i.Status)
		if !ok || !i.StateSince.Before(now) {
			return nil
		}

		return []Span{{From: i.StateSince, To: now, Kind: kind}}
	}

	var out []Span

	for k := range evs {
		e := &evs[k]

		kind, ok := statusKind(store.Status(e.NewValue))
		if !ok || !e.TS.Before(now) {
			continue
		}

		end := now
		if k+1 < len(evs) && evs[k+1].TS.Before(now) {
			end = evs[k+1].TS
		}

		out = append(out, Span{From: e.TS, To: end, Kind: kind})
	}

	return out
}

func (b *builder) forecast(i *store.Issue) []Span {
	f := b.in.Forecast

	r, ok := f.Remaining[i.ID]
	if !ok || i.Status == store.StatusClosed {
		return nil
	}

	total := r.Active + r.Wait
	start := b.in.Now.Add(minutes(f.Finish(i.ID) - total))
	first, second := KindForecastActive, KindForecastWait
	firstMin, secondMin := r.Active, r.Wait

	if i.Status == store.StatusWaiting {
		first, second, firstMin, secondMin = second, first, secondMin, firstMin
	}

	mid := start.Add(minutes(firstMin))

	var out []Span
	if firstMin > 0 {
		out = append(out, Span{From: start, To: mid, Kind: first})
	}

	if secondMin > 0 {
		out = append(out, Span{From: mid, To: mid.Add(minutes(secondMin)), Kind: second})
	}

	return out
}

func minutes(m float64) time.Duration { return time.Duration(m * float64(time.Minute)) }

// rollup merges the leaves under i: their actual and forecast spans as they are,
// the estimates as one envelope, and the forecast extended to the goal's ETA.
func (b *builder) rollup(i *store.Issue, eta time.Time) []Span {
	var (
		spans    []Span
		estimate Span
		lastEnd  time.Time
	)

	for _, d := range b.in.Graph.Descendants(i.ID) {
		if !b.in.Graph.Leaf(d) {
			continue
		}

		for _, s := range b.leafSpans(d) {
			if s.Kind == KindEstimate {
				estimate = envelope(estimate, s)

				continue
			}

			spans = append(spans, s)

			if s.Kind <= KindForecastActive && s.To.After(lastEnd) {
				lastEnd = s.To
			}
		}
	}

	if estimate.Kind == KindEstimate && !estimate.To.IsZero() {
		spans = append(spans, estimate)
	}

	if i.Status == store.StatusClosed {
		return spans
	}

	if lastEnd.Before(b.in.Now) {
		lastEnd = b.in.Now
	}

	if eta.After(lastEnd) {
		spans = append(spans, Span{From: lastEnd, To: eta, Kind: KindForecastActive})
	}

	return spans
}

func envelope(acc, s Span) Span {
	if acc.To.IsZero() {
		return s
	}

	if s.From.Before(acc.From) {
		acc.From = s.From
	}

	if s.To.After(acc.To) {
		acc.To = s.To
	}

	return acc
}
