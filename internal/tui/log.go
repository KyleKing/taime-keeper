package tui

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kyleking/aragonite/filter"
	"github.com/kyleking/aragonite/tui/glyph"

	"github.com/kyleking/taime-keeper/internal/store"
)

const (
	scopeKind   = "kind"
	scopeActor  = "actor"
	hoursShown  = 24
	topKinds    = 6
	sparkSteps  = "▁▂▃▄▅▆"
	hourCellMax = 3
	promptCaret = "▏"
	eventClosed = "closed"
)

// logFilter is the Log tab's narrowing query. Words match the issue, subject, kind, and actor of an event, and
// kind: and actor: words match those fields alone.
type logFilter struct {
	query  string
	typing bool
}

func (f logFilter) on() bool { return f.query != "" || f.typing }

// keeps answers whether an event passes the query.
func (m *Model) keeps(f logFilter, e *store.Event) bool {
	if f.query == "" {
		return true
	}

	text, scoped := filter.Tokens(f.query, scopeKind, scopeActor)

	if want := scoped[scopeKind]; len(want) > 0 && !slices.ContainsFunc(want, func(w string) bool {
		return strings.HasPrefix(strings.ToLower(e.Kind), strings.ToLower(w))
	}) {
		return false
	}

	if want := scoped[scopeActor]; len(want) > 0 && !slices.ContainsFunc(want, func(w string) bool {
		return filter.Match(w, e.Actor)
	}) {
		return false
	}

	return text == "" || filter.Match(text, e.IssueID+" "+m.eventSubject(e)+" "+e.Kind+" "+e.Actor)
}

// shown answers the events the query keeps, newest first.
func (m *Model) shown() []store.Event {
	if m.logf.query == "" {
		return m.logEvents
	}

	out := make([]store.Event, 0, len(m.logEvents))

	for k := range m.logEvents {
		if m.keeps(m.logf, &m.logEvents[k]) {
			out = append(out, m.logEvents[k])
		}
	}

	return out
}

// buildLog orders the snapshot's events newest first, and groups the last day's by actor, oldest first.
func buildLog(s Snapshot) ([]store.Event, map[string][]store.Event) {
	newest := slices.Clone(s.Log)
	slices.Reverse(newest)

	by := map[string][]store.Event{}
	from := s.Report.Generated.Add(-SessionWindow)

	for k := range s.Log {
		if e := &s.Log[k]; e.Actor != "" && !e.TS.Before(from) {
			by[e.Actor] = append(by[e.Actor], *e)
		}
	}

	return newest, by
}

func (m *Model) logRows() []row {
	evs := m.shown()
	rows := make([]row, 0, len(evs))
	now := m.snap.Report.Generated
	day := ""

	for k := range evs {
		e := &evs[k]
		name, change := m.eventParts(e)
		r := row{
			id: fmt.Sprintf("e%d", e.ID), mark: logMark(e.Kind), markFace: m.logFace(e), title: name, meta: change,
			lead: e.TS.In(m.loc).Format("15:04"), titleRows: 1, recede: quietKind(e.Kind),
		}

		if d := dayLabel(now.In(m.loc), e.TS.In(m.loc)); d != day {
			day, r.section = d, d
			r.note = strconv.Itoa(m.dayCount(evs[k:], d, now))
		}

		rows = append(rows, r)
	}

	return rows
}

// dayCount is how many events from the head of evs fall on day.
func (m *Model) dayCount(evs []store.Event, day string, now time.Time) int {
	n := 0

	for n < len(evs) && dayLabel(now.In(m.loc), evs[n].TS.In(m.loc)) == day {
		n++
	}

	return n
}

func dayLabel(now, t time.Time) string {
	y, mo, d := t.Date()
	ny, nmo, nday := now.Date()

	switch {
	case y == ny && mo == nmo && d == nday:
		return "Today"
	case t.AddDate(0, 0, 1).Format(time.DateOnly) == now.Format(time.DateOnly):
		return "Yesterday"
	}

	return t.Format("Mon Jan 2")
}

func logMark(kind string) string {
	switch kind {
	case "created":
		return "+"
	case "claimed":
		return "▸"
	case "status":
		return "→"
	case eventClosed:
		return "✓"
	case "reopened":
		return kindGlyphs[kindFollowup]
	case wordAsked:
		return kindGlyphs[kindQuestion]
	case "answered":
		return "!"
	case "commented":
		return "#"
	}

	return missing
}

// quietKind is bookkeeping that recedes: a closed issue, a session boundary, a forecast snapshot.
func quietKind(kind string) bool {
	switch kind {
	case eventClosed, "session_start", "session_end", "snapshot":
		return true
	}

	return false
}

// eventSubject is what an event is about: its issue's title and what changed, or its own text.
func (m *Model) eventSubject(e *store.Event) string {
	name, change := m.eventParts(e)
	if change == "" {
		return name
	}

	return name + " · " + change
}

// eventParts splits an event into what it is about (its issue's title, or a session or snapshot) and what changed.
func (m *Model) eventParts(e *store.Event) (string, string) {
	change := eventChange(e)

	switch e.Kind {
	case "dep_added":
		change = "depends on " + m.issueName(e.NewValue)
	case "estimated":
		change = "estimate " + change
	}

	if e.IssueID != "" {
		name := m.issueName(e.IssueID)
		if change == name {
			change = ""
		}

		return name, change
	}

	switch e.Kind {
	case "session_start":
		return "session started", change
	case "session_end":
		return "session ended", change
	case "snapshot":
		return "forecast snapshot", change
	}

	return orMissing(change), ""
}

// issueName is an issue's title, or its id when the snapshot does not hold it.
func (m *Model) issueName(id string) string {
	if i := m.snap.Report.Graph.Issue(id); i != nil {
		return i.Title
	}

	return id
}

func eventChange(e *store.Event) string {
	switch {
	case e.OldValue != "" && e.NewValue != "":
		return e.OldValue + " → " + e.NewValue
	case e.NewValue != "":
		return e.NewValue
	}

	return e.OldValue
}

func (m *Model) logFace(e *store.Event) lipgloss.Style {
	sk := &m.st.skin

	switch {
	case e.Kind == wordAsked:
		return sk.Accent.Bold(true)
	case quietKind(e.Kind):
		return sk.Muted
	}

	return sk.Body
}

func (m *Model) selectedEvent() *store.Event {
	if m.tab != tabLog || m.sel[tabLog] == "" {
		return nil
	}

	for k := range m.logEvents {
		if fmt.Sprintf("e%d", m.logEvents[k].ID) == m.sel[tabLog] {
			return &m.logEvents[k]
		}
	}

	return nil
}

func (m *Model) logPane(w, h int) []string {
	if e := m.selectedEvent(); e != nil {
		return m.eventDetail(e, w, h)
	}

	return m.logOverview(w, h)
}

// logOverview is the pane with nothing selected: events per hour for each kind across the last day.
func (m *Model) logOverview(w, h int) []string {
	sk := &m.st.skin
	now := m.snap.Report.Generated
	evs := m.shown()
	buckets := map[string][hoursShown]int{}
	total := [hoursShown]int{}
	counts := map[string]int{}

	for k := range evs {
		ago := int(now.Sub(evs[k].TS) / time.Hour)
		if ago < 0 || ago >= hoursShown {
			continue
		}

		b := buckets[evs[k].Kind]
		b[hoursShown-1-ago]++
		buckets[evs[k].Kind] = b
		total[hoursShown-1-ago]++
		counts[evs[k].Kind]++
	}

	note := fmt.Sprintf("%d in %dh", sum(total[:]), hoursShown)
	if m.logf.query != "" {
		note += " · filtered"
	}

	cw := max(min((w-barLabelWidth-5)/hoursShown, hourCellMax), 1) //nolint:mnd // the count and its gutters
	out := []string{sk.Rule("Events per hour", note, w), ""}
	out = append(out, m.sparkLine("all", total[:], sum(total[:]), slices.Max(total[:]), cw, true))

	kinds := slices.Sorted(maps.Keys(counts))
	slices.SortStableFunc(kinds, func(a, b string) int { return counts[b] - counts[a] })
	kinds = kinds[:min(len(kinds), topKinds)]
	peak := 0

	for _, k := range kinds {
		b := buckets[k]
		peak = max(peak, slices.Max(b[:]))
	}

	for _, k := range kinds {
		b := buckets[k]
		out = append(out, m.sparkLine(k, b[:], counts[k], peak, cw, false))
	}

	axis := axisLabel(hoursShown, hoursShown*cw)
	out = append(out, sk.Subtitle.Render(fmt.Sprintf("%-*s %s", barLabelWidth, "", axis)))

	return out[:min(h, len(out))]
}

// axisLabel spans width cells from hours ago to now.
func axisLabel(hours, width int) string {
	left, right := fmt.Sprintf("-%dh", hours), "now"

	return left + strings.Repeat(" ", max(width-len(left)-len(right), 1)) + right
}

func sum(v []int) int {
	n := 0
	for _, x := range v {
		n += x
	}

	return n
}

// sparkLine draws counts per hour as cw cells each, scaled to peak. The tallest step stops short of a full cell so
// stacked rows stay apart.
func (m *Model) sparkLine(label string, counts []int, total, peak, cw int, strong bool) string {
	sk := &m.st.skin
	steps := []rune(sparkSteps)
	peak = max(peak, 1)

	var b strings.Builder

	for _, c := range counts {
		g := " "
		if c > 0 {
			g = string(steps[(min(c, peak)*len(steps)-1)/peak])
		}

		b.WriteString(strings.Repeat(g, cw))
	}

	face := sk.Subtitle
	if strong {
		face = sk.Accent
	}

	return sk.Body.Render(fmt.Sprintf("%-*s", barLabelWidth, label)) + " " + face.Render(b.String()) + " " +
		sk.Body.Render(fmt.Sprintf("%3d", total))
}

// eventDetail is the reading pane for one event, with its data as indented JSON.
func (m *Model) eventDetail(e *store.Event, w, h int) []string {
	sk := &m.st.skin
	now := m.snap.Report.Generated
	head := sk.Heading.Render(fmt.Sprintf("#%d", e.ID)) + " " + sk.Body.Render(e.Kind)
	facts := []fact{
		{"When", e.TS.In(m.loc).Format("Mon Jan 2 15:04:05") + " · " + ago(now, e.TS) + " ago"},
		{"Actor", m.actorNote(e.Actor)},
		{"Issue", m.titled([]string{e.IssueID})},
	}

	if e.OldValue != "" {
		facts = append(facts, fact{"Old", e.OldValue})
	}

	if e.NewValue != "" {
		facts = append(facts, fact{"New", e.NewValue})
	}

	out := append([]string{fit(head, w)}, m.factLines(facts, w)...)

	if data := m.dataLines(e, w); len(data) > 0 {
		out = append(append(out, ""), m.block("Data", data, w)...)
	}

	return out[:min(len(out), h)]
}

// actorNote is who wrote an event: the session and its branch, or the user.
func (m *Model) actorNote(actor string) string {
	if actor == "" {
		return missing
	}

	for k := range m.sessions {
		if s := &m.sessions[k].s; s.ID == actor {
			return strings.TrimSpace(shortActor(actor) + " " + s.Branch)
		}
	}

	return shortActor(actor)
}

func (m *Model) dataLines(e *store.Event, w int) []string {
	if len(e.Data) == 0 {
		return nil
	}

	raw, err := json.MarshalIndent(e.Data, "", "  ")
	if err != nil {
		return []string{m.st.skin.Error.Render(err.Error())}
	}

	lines := strings.Split(glyph.Settle(string(raw)), "\n")
	out := make([]string, len(lines))

	for k, l := range lines {
		out[k] = m.st.skin.Body.Render(ansi.Truncate(l, w, "…"))
	}

	return out
}

// filterLine is the prompt above the Log list while a query is typed or kept.
func (m *Model) filterLine(w int) string {
	sk := &m.st.skin
	text := sk.Body.Render(m.logf.query)

	if m.logf.typing {
		return fit(sk.Accent.Render("/ ")+text+sk.Accent.Render(promptCaret), w)
	}

	count := fmt.Sprintf("  %d of %d", len(m.shown()), len(m.logEvents))

	return fit(sk.Accent.Render("/ ")+text+sk.Muted.Render(count), w)
}

// typeFilter edits the query a key at a time: a rune adds, backspace removes, enter keeps, esc drops it.
func (m *Model) typeFilter(msg tea.KeyPressMsg) {
	switch k := msg.String(); k {
	case keyEnter:
		m.logf.typing = false
	case keyEsc, "ctrl+c":
		m.logf = logFilter{}
	case "backspace":
		if r := []rune(m.logf.query); len(r) > 0 {
			m.logf.query = string(r[:len(r)-1])
		}
	case "ctrl+u":
		m.logf.query = ""
	default:
		m.logf.query += msg.Text
	}

	m.reselect(tabLog)
}

func (m *Model) logChip() int { return len(m.logEvents) }
