// Package gantt draws plan data as a terminal timeline: predicted against
// actual time per issue, the forecast past now, due days, and the critical
// path. It renders classed runs of text and leaves color to the caller.
package gantt

import "time"

// Kind is what a span of time represents.
type Kind int

// Kinds, from the lowest paint priority to the highest.
const (
	KindEstimate Kind = iota
	KindForecastWait
	KindForecastActive
	KindWait
	KindActive
)

// Span is one stretch of time of one kind on a row.
type Span struct {
	From time.Time
	To   time.Time
	Kind Kind
}

// Row is one line of the chart.
type Row struct {
	Due         time.Time // the end of the due day; zero when there is none
	ID          string
	Label       string
	Note        string // drawn just past the bar's last mark when it fits, as a direct label
	Spans       []Span
	Depth       int
	Critical    bool
	Late        bool
	AtRisk      bool
	Done        bool
	Selected    bool
	Leaf        bool
	Unestimated bool
}

// Chart is rows plus a one-line summary of them.
type Chart struct {
	// From and To, when set, fix the chart's window and win over Window.
	From, To time.Time
	Summary  string
	Rows     []Row
	// Window, when set, fixes the chart to that long before Options.Now, plus a margin after it.
	Window time.Duration
	Focus  bool // the window fits the open leaves, see Options.Focus
}
