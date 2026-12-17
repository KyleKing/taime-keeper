package tui

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kyleking/aragonite/tui/glyph"

	"github.com/kyleking/taime-keeper/internal/store"
)

// entry is one Log row: an issue's events from the same minute, or the events a session wrote about itself.
type entry struct {
	// evs is newest first.
	evs []store.Event
	// burst marks a session's run of newly planned issues folded into one row.
	burst bool
}

func (en *entry) head() *store.Event { return &en.evs[0] }

// id names the row by its oldest event, which newer events joining it leave alone.
func (en *entry) id() string { return fmt.Sprintf("e%d", en.evs[len(en.evs)-1].ID) }

func (en *entry) session() bool { return sessionKind(en.head().Kind) }

// sessionKind is an event a session writes about itself rather than about an issue.
func sessionKind(kind string) bool {
	switch kind {
	case eventSessionStart, eventSessionEnd, eventSnapshot:
		return true
	}

	return false
}

// entries groups events, newest first, into Log rows. A session's own events (start, end, forecast snapshots) fold
// into one row placed at its newest.
func entries(evs []store.Event) []entry {
	out := make([]entry, 0, len(evs))
	sessions := map[string]int{}

	for k := range evs {
		e := evs[k]

		if sessionKind(e.Kind) {
			if at, ok := sessions[e.Actor]; ok {
				out[at].evs = append(out[at].evs, e)

				continue
			}

			sessions[e.Actor] = len(out)
			out = append(out, entry{evs: []store.Event{e}})

			continue
		}

		if n := len(out); n > 0 {
			last := out[n-1].head()
			if last.IssueID == e.IssueID && last.TS.Truncate(time.Minute).Equal(e.TS.Truncate(time.Minute)) {
				out[n-1].evs = append(out[n-1].evs, e)

				continue
			}
		}

		out = append(out, entry{evs: []store.Event{e}})
	}

	return foldBursts(out)
}

// burstGap is how close in time a session's newly planned issues must be to fold into one row.
const burstGap = 10 * time.Minute

// foldBursts folds neighboring rows in which one session created and planned issues into a single row.
func foldBursts(ens []entry) []entry {
	out := make([]entry, 0, len(ens))

	for _, en := range ens {
		if n := len(out); n > 0 && planned(&out[n-1]) && planned(&en) &&
			out[n-1].head().Actor == en.head().Actor &&
			out[n-1].evs[len(out[n-1].evs)-1].TS.Sub(en.head().TS) <= burstGap {
			out[n-1].evs, out[n-1].burst = append(out[n-1].evs, en.evs...), true

			continue
		}

		out = append(out, en)
	}

	return out
}

// planned answers whether a row creates an issue and does nothing past planning and claiming it.
func planned(en *entry) bool {
	created := false

	for k := range en.evs {
		switch kind := en.evs[k].Kind; {
		case kind == eventCreated:
			created = true
		case !planKind(kind) && kind != eventClaimed:
			return false
		}
	}

	return created && en.head().Actor != ""
}

// issues lists the burst's issues, oldest first.
func (en *entry) issues() []string {
	var ids []string

	for k := range slices.Backward(en.evs) {
		if id := en.evs[k].IssueID; id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}

	return ids
}

func (en *entry) burstName() string {
	name := fmt.Sprintf("planned %d issues", len(en.issues()))

	claimed := 0

	for k := range en.evs {
		if en.evs[k].Kind == eventClaimed {
			claimed++
		}
	}

	if claimed > 0 {
		name += fmt.Sprintf(", started %d", claimed)
	}

	return name
}

// markRank orders kinds by how much a row's mark should say about them, most first.
var markRank = []string{
	eventClosed, eventReopened, eventHandoff, wordAsked, eventAnswered, "commented", "status", eventClaimed,
	eventCreated,
}

// lead is the event that names the row's mark and face.
func (en *entry) lead() *store.Event {
	best := 0

	for k := range en.evs {
		if rank(en.evs[k].Kind) < rank(en.evs[best].Kind) {
			best = k
		}
	}

	return &en.evs[best]
}

func rank(kind string) int {
	if k := slices.Index(markRank, kind); k >= 0 {
		return k
	}

	return len(markRank)
}

func (en *entry) quiet() bool {
	return !slices.ContainsFunc(en.evs, func(e store.Event) bool { return !quietKind(e.Kind) })
}

// changes is what the row's events did, oldest first, with repeats dropped.
func (m *Model) changes(en *entry) string {
	switch {
	case en.session():
		return m.sessionHours(en)
	case en.burst:
		names := make([]string, 0, len(en.issues()))
		for _, id := range en.issues() {
			names = append(names, m.issueName(id))
		}

		return strings.Join(names, " · ")
	case en.head().IssueID == "":
		return ""
	}

	out := make([]string, 0, len(en.evs))

	for k := len(en.evs) - 1; k >= 0; k-- {
		if c := m.change(&en.evs[k]); c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}

	return strings.Join(out, " · ")
}

// change is one event's effect in a few words.
func (m *Model) change(e *store.Event) string {
	switch e.Kind {
	case eventCreated:
		return ""
	case eventClaimed, eventClosed, eventReopened, eventHandoff:
		return words(e.Kind)
	case eventDepAdded:
		return "after " + m.issueName(e.NewValue)
	case eventEstimated:
		return estimateWords(e.NewValue)
	case "label_added":
		return "label " + e.NewValue
	}

	return words(eventChange(e))
}

// estimateWords reads "active=30m wait=1h" as "est 30m +1h".
func estimateWords(v string) string {
	parts := map[string]string{}

	for f := range strings.FieldsSeq(v) {
		if key, val, ok := strings.Cut(f, "="); ok {
			parts[key] = val
		}
	}

	out := "est " + orMissing(parts["active"])
	if w := parts["wait"]; w != "" && w != "-" && w != "0m" {
		out += " +" + w
	}

	return out
}

// words turns a stored state like in_progress into prose.
func words(s string) string { return strings.ReplaceAll(s, "_", " ") }

// sessionHours is when a session's own events ran, and its branch when one was recorded.
func (m *Model) sessionHours(en *entry) string {
	from, to := en.evs[len(en.evs)-1].TS.In(m.loc), en.head().TS.In(m.loc)
	span := from.Format("15:04")

	if !to.Equal(from) {
		span += "–" + to.Format("15:04")
	}

	if b := m.sessionBranch(en.head().Actor); b != "" {
		span += " · " + b
	}

	return span
}

// sessionBranch is the branch or worktree a session recorded when it started.
func (m *Model) sessionBranch(actor string) string {
	for k := range m.logEvents {
		e := &m.logEvents[k]
		if e.Actor != actor || e.Kind != eventSessionStart {
			continue
		}

		if b, ok := e.Data["branch"].(string); ok && b != "" {
			return b
		}

		if w, ok := e.Data["worktree"].(string); ok && w != "" {
			return path.Base(w)
		}
	}

	return ""
}

// entryLine is a Log row on one line: its time, mark, what it is about, and what changed.
func (m *Model) entryLine(en *entry, w int) string {
	sk := &m.st.skin
	head := sk.Subtitle.Render(en.head().TS.In(m.loc).Format("15:04")) + " " +
		m.logFace(en.lead()).Render(logMark(en.lead().Kind)) + " " + sk.Body.Render(glyph.Settle(m.entryName(en)))

	if c := m.changes(en); c != "" {
		head += sk.Subtitle.Render(" · " + glyph.Settle(c))
	}

	return fit(head, w)
}
