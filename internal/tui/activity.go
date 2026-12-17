package tui

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/kyleking/aragonite/tui/glyph"

	"github.com/kyleking/taime-keeper/internal/store"
)

const (
	histRows    = 3
	histLevels  = 8
	histCellMax = 4
	// The room right of the bars for the peak count and the sessions label.
	histGutter = 10
	tickRoom   = 8
	day        = 24 * time.Hour
)

var (
	histSteps = []rune(" ▁▂▃▄▅▆▇█")
	// The calendar steps a bucket or a tick may take, finest first.
	bucketLadder = []time.Duration{time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, day, 7 * day}
)

// timeBuckets is a span cut into equal calendar steps that fit a width.
type timeBuckets struct {
	start time.Time
	step  time.Duration
	n     int
	cw    int
}

// bucketsFor picks the finest calendar step whose buckets from oldest to now fit cols cells, at most histCellMax each.
func bucketsFor(oldest, now time.Time, cols int) timeBuckets {
	for _, step := range bucketLadder {
		start := floorTo(oldest, step)
		n := int(now.Sub(start)/step) + 1

		if n <= cols || step == bucketLadder[len(bucketLadder)-1] {
			return timeBuckets{start: start, step: step, n: n, cw: max(min(cols/max(n, 1), histCellMax), 1)}
		}
	}

	return timeBuckets{}
}

// floorTo is the latest calendar boundary of step at or before t, counted from local midnight.
func floorTo(t time.Time, step time.Duration) time.Time {
	y, mo, d := t.Date()
	midnight := time.Date(y, mo, d, 0, 0, 0, 0, t.Location())

	switch {
	case step > day:
		return midnight.AddDate(0, 0, -int((midnight.Weekday()+6)%7)) //nolint:mnd // weeks start on Monday
	case step == day:
		return midnight
	}

	return midnight.Add(time.Duration(int64(t.Sub(midnight)/step)) * step)
}

func (b timeBuckets) index(t time.Time) int { return int(t.Sub(b.start) / b.step) }

func (b timeBuckets) at(k int) time.Time { return b.start.Add(time.Duration(k) * b.step) }

// activity is the pane with nothing selected: issue events per bucket across the span the list covers, with the
// sessions that ran beneath and a count by kind.
func (m *Model) activity(w, h int) []string {
	sk := &m.st.skin
	now := m.snap.Report.Generated.In(m.loc)
	evs := m.shown()
	issues := slices.DeleteFunc(slices.Clone(evs), func(e store.Event) bool { return e.IssueID == "" })

	if len(issues) == 0 {
		return []string{sk.Rule("Activity", "", w), "", sk.Subtitle.Render("No issue events to chart.")}
	}

	oldest := slices.MinFunc(evs, func(a, b store.Event) int { return a.TS.Compare(b.TS) }).TS.In(m.loc)
	b := bucketsFor(oldest, now, w-histGutter)
	counts := make([]int, b.n)

	for k := range issues {
		if i := b.index(issues[k].TS.In(m.loc)); i >= 0 && i < b.n {
			counts[i]++
		}
	}

	note := fmt.Sprintf("%d issue events · per %s", len(issues), stepWords(b.step))
	if m.logf.query != "" {
		note += " · filtered"
	}

	out := make([]string, 0, h)
	out = append(out, sk.Rule("Activity", note, w), "")
	out = append(out, m.histogram(counts, b.cw)...)
	out = append(out, m.sessionStrip(b), m.ticks(b, w), "")
	out = append(out, m.todayDigest(issues, w, h-len(out))...)

	return out[:min(h, len(out))]
}

// histogram draws counts as histRows rows of eighth blocks, cw cells per bucket with a cell between buckets when
// there is room, and the peak count right of the top row.
func (m *Model) histogram(counts []int, cw int) []string {
	sk := &m.st.skin
	peak := max(slices.Max(counts), 1)
	bar := cw
	if cw > 2 { //nolint:mnd // a gap only once a bar keeps two cells
		bar = cw - 1
	}

	out := make([]string, histRows)

	for r := range histRows {
		floor := (histRows - 1 - r) * histLevels

		var line strings.Builder

		for _, c := range counts {
			units := 0
			if c > 0 {
				units = max((c*histRows*histLevels+peak-1)/peak, 1)
			}

			g := string(histSteps[min(max(units-floor, 0), histLevels)])
			line.WriteString(strings.Repeat(g, bar) + strings.Repeat(" ", max(cw-bar, 0)))
		}

		out[r] = sk.Accent.Render(line.String())
		if r == 0 {
			out[r] += " " + sk.Body.Render(strconv.Itoa(peak))
		}
	}

	return out
}

// sessionStrip underlines the buckets in which any session was writing events.
func (m *Model) sessionStrip(b timeBuckets) string {
	sk := &m.st.skin
	on := make([]bool, b.n)

	for _, span := range m.sessionSpans() {
		from, to := max(b.index(span[0].In(m.loc)), 0), min(b.index(span[1].In(m.loc)), b.n-1)
		for k := from; k <= to; k++ {
			on[k] = true
		}
	}

	var line strings.Builder

	for _, o := range on {
		g := " "
		if o {
			g = "━"
		}

		line.WriteString(strings.Repeat(g, b.cw))
	}

	return sk.Subtitle.Render(line.String()) + " " + sk.Subtitle.Render("sessions")
}

// sessionSpans is each session's first and last event.
func (m *Model) sessionSpans() [][2]time.Time {
	spans := map[string][2]time.Time{}

	for k := range m.logEvents {
		e := &m.logEvents[k]
		if e.Actor == "" || strings.HasPrefix(e.Actor, "user:") {
			continue
		}

		s, ok := spans[e.Actor]
		if !ok {
			s = [2]time.Time{e.TS, e.TS}
		}

		spans[e.Actor] = [2]time.Time{minTime(s[0], e.TS), maxTime(s[1], e.TS)}
	}

	return slices.Collect(maps.Values(spans))
}

// ticks labels calendar boundaries under the buckets: a day name at midnight and the hour elsewhere, on the finest
// ladder step that leaves tickRoom cells between labels.
func (m *Model) ticks(b timeBuckets, w int) string {
	every := bucketLadder[len(bucketLadder)-1]

	for _, s := range bucketLadder {
		if s >= b.step && int(s/b.step)*b.cw >= tickRoom {
			every = s

			break
		}
	}

	line := []rune(strings.Repeat(" ", w))
	free := 0

	for k := range b.n {
		t := b.at(k)
		if !t.Equal(floorTo(t, every)) {
			continue
		}

		label := t.Format("15:04")
		if t.Hour() == 0 {
			label = t.Format("Mon 2")
		}

		col := k * b.cw
		if col < free || col+len(label) > w {
			continue
		}

		copy(line[col:], []rune(label))
		free = col + len(label) + 1
	}

	return m.st.skin.Subtitle.Render(strings.TrimRight(string(line), " "))
}

func stepWords(d time.Duration) string {
	switch {
	case d == time.Hour:
		return "hour"
	case d < day:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	case d == day:
		return "day"
	}

	return "week"
}

// todayDigest is what agents finished and raised today: a count of each outcome, then the closed issues by name.
func (m *Model) todayDigest(evs []store.Event, w, h int) []string {
	sk := &m.st.skin
	now := m.snap.Report.Generated.In(m.loc)
	n := map[string]int{}

	var closed []string

	for k := range evs {
		e := &evs[k]
		if !sameDay(e.TS.In(m.loc), now) {
			continue
		}

		n[e.Kind]++

		if e.Kind == eventClosed && !slices.Contains(closed, e.IssueID) {
			closed = append(closed, e.IssueID)
		}
	}

	var parts []string

	for _, k := range []string{eventClosed, wordAsked, eventAnswered, eventReopened, eventHandoff, eventClaimed} {
		if n[k] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d %s", logMark(k), n[k], words(k)))
		}
	}

	if len(parts) == 0 {
		parts = append(parts, "nothing finished or raised yet")
	}

	out := append(m.block("Today", nil, w), sk.Body.Render(ansi.Truncate(strings.Join(parts, "  "), w, "…")), "")

	for _, id := range closed {
		if len(out) >= h {
			break
		}

		mark := sk.Success.Render(logMark(eventClosed))
		out = append(out, fit(mark+" "+sk.Body.Render(glyph.Settle(m.issueName(id))), w))
	}

	return out
}
