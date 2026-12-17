package tui

import (
	"encoding/json"
	"fmt"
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
	scopeKind         = "kind"
	scopeActor        = "actor"
	hoursShown        = 24
	topKinds          = 6
	sparkSteps        = "▁▂▃▄▅▆"
	hourCellMax       = 3
	promptCaret       = "▏"
	eventClosed       = "closed"
	eventClaimed      = "claimed"
	eventCreated      = "created"
	eventReopened     = "reopened"
	eventSessionEnd   = "session_end"
	eventSessionStart = "session_start"
	eventSnapshot     = "snapshot"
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
	ens := entries(m.shown())
	rows := make([]row, 0, len(ens))
	now := m.snap.Report.Generated
	day, last := "", ""

	for k := range ens {
		en := &ens[k]
		e := en.head()
		r := row{
			id: en.id(), mark: logMark(en.lead().Kind), markFace: m.logFace(en.lead()), title: m.entryName(en),
			aside: m.changes(en), lead: e.TS.In(m.loc).Format("15:04"), titleRows: 1, recede: en.quiet(),
		}

		if d := dayLabel(now.In(m.loc), e.TS.In(m.loc)); d != day {
			day, last, r.section = d, "", d
			r.note = strconv.Itoa(m.dayCount(ens[k:], d, now))
		}

		if r.lead == last {
			r.lead = strings.Repeat(" ", len(last))
		} else {
			last = r.lead
		}

		rows = append(rows, r)
	}

	return rows
}

// entryName is what a row is about: its issue's title, or its session.
func (m *Model) entryName(en *entry) string {
	switch {
	case en.session():
		return "session " + shortActor(en.head().Actor)
	case en.head().IssueID == "":
		return orMissing(eventChange(en.head()))
	}

	return m.issueName(en.head().IssueID)
}

// dayCount is how many events the entries from the head of ens hold on day.
func (m *Model) dayCount(ens []entry, day string, now time.Time) int {
	n := 0

	for k := 0; k < len(ens) && dayLabel(now.In(m.loc), ens[k].head().TS.In(m.loc)) == day; k++ {
		n += len(ens[k].evs)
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
	case eventCreated:
		return "+"
	case eventClaimed:
		return "▸"
	case "status":
		return "→"
	case eventClosed:
		return "✓"
	case eventReopened:
		return kindGlyphs[kindFollowup]
	case wordAsked:
		return kindGlyphs[kindQuestion]
	case "answered":
		return "!"
	case "commented":
		return "#"
	}

	if sessionKind(kind) {
		return " "
	}

	return missing
}

// quietKind is bookkeeping that recedes: a closed issue, a session boundary, a forecast snapshot.
func quietKind(kind string) bool {
	switch kind {
	case eventClosed, eventSessionStart, eventSessionEnd, eventSnapshot:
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
	case eventSessionStart:
		return "session started", change
	case eventSessionEnd:
		return "session ended", change
	case eventSnapshot:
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

// selectedEntry is the Log row the cursor is on, with its events.
func (m *Model) selectedEntry() *entry {
	if m.tab != tabLog || m.sel[tabLog] == "" {
		return nil
	}

	for _, en := range entries(m.shown()) {
		if en.id() == m.sel[tabLog] {
			return &en
		}
	}

	return nil
}

func (m *Model) logPane(w, h int) []string {
	if en := m.selectedEntry(); en != nil {
		return m.entryDetail(en, w, h)
	}

	return m.activity(w, h)
}

// entryDetail is the reading pane for one Log row: its events, then the rest of what its session wrote nearby.
func (m *Model) entryDetail(en *entry, w, h int) []string {
	sk := &m.st.skin
	now := m.snap.Report.Generated
	e := en.head()
	head := m.logFace(en.lead()).Render(logMark(en.lead().Kind)) + " " + sk.Heading.Render(m.entryName(en))
	facts := []fact{
		{"When", e.TS.In(m.loc).Format("Mon Jan 2 15:04") + " · " + ago(now, e.TS) + " ago"},
		{"Session", m.actorNote(e.Actor)},
	}

	if !en.session() {
		facts = append(facts, fact{"Issue", e.IssueID})
	}

	out := append([]string{fit(head, w), ""}, m.factLines(facts, w)...)
	out = append(append(out, ""), m.block("Events", m.eventLines(en.evs, w), w)...)

	if len(en.evs) == 1 {
		if data := m.dataLines(e, w); len(data) > 0 {
			out = append(append(out, ""), m.block("Data", data, w)...)
		}
	}

	if near := m.nearby(en, min(h-len(out)-2, nearbyMax)); len(near) > 0 { //nolint:mnd // the gap and the heading
		out = append(append(out, ""), m.block("Same session", m.eventLines(near, w), w)...)
	}

	return out[:min(len(out), h)]
}

// eventLines lists events, oldest first, as a time, a kind, and what changed.
func (m *Model) eventLines(evs []store.Event, w int) []string {
	sk := &m.st.skin
	out := make([]string, 0, len(evs))

	for k := len(evs) - 1; k >= 0; k-- {
		e := &evs[k]
		what := m.change(e)

		if e.IssueID != "" && !slices.ContainsFunc(evs, func(o store.Event) bool { return o.IssueID != e.IssueID }) {
			what = orMissing(what)
		} else if e.IssueID != "" {
			what = strings.TrimSuffix(m.issueName(e.IssueID)+" · "+what, " · ")
		}

		line := sk.Subtitle.Render(e.TS.In(m.loc).Format("15:04")) + " " +
			sk.Body.Render(fmt.Sprintf("%-*s", kindWidth, words(e.Kind))) + " " + sk.Body.Render(glyph.Settle(what))
		out = append(out, fit(line, w))
	}

	return out
}

const (
	kindWidth = 13
	nearbyMax = 8
)

// nearby is up to n of the other events the row's session wrote, closest in time first, then ordered newest first.
func (m *Model) nearby(en *entry, n int) []store.Event {
	actor := en.head().Actor
	if n <= 0 || actor == "" {
		return nil
	}

	at := en.head().TS
	out := make([]store.Event, 0, n)

	for k := range m.logEvents {
		e := m.logEvents[k]
		mine := slices.ContainsFunc(en.evs, func(o store.Event) bool { return o.ID == e.ID })
		if e.Actor == actor && e.IssueID != "" && !mine {
			out = append(out, e)
		}
	}

	slices.SortFunc(out, func(a, b store.Event) int { return int(abs(a.TS.Sub(at)) - abs(b.TS.Sub(at))) })
	out = out[:min(n, len(out))]
	slices.SortFunc(out, func(a, b store.Event) int { return b.TS.Compare(a.TS) })

	return out
}

func abs(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}

	return d
}

// actorNote is who wrote an event: the session and its branch, or the user.
func (m *Model) actorNote(actor string) string {
	if actor == "" {
		return missing
	}

	for k := range m.sessions {
		if s := &m.sessions[k].s; s.ID == actor && s.Branch != "" {
			return shortActor(actor) + " · " + s.Branch
		}
	}

	if b := m.sessionBranch(actor); b != "" {
		return shortActor(actor) + " · " + b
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
