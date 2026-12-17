package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

type kind int

// Kinds, in the order the overview counts them.
const (
	kindQuestion kind = iota
	kindWaiting
	kindFollowup
	kindRisk
	kindCount
)

// Kind glyphs: a question, a wait on the human, a fired follow-up, and a goal at risk.
var kindGlyphs = [kindCount]string{"?", "◷", "↻", "!"}

var kindNames = [kindCount]string{"questions", "wait on you", "follow-ups", "off track"}

// item is one row of the inbox: something that needs the human.
type item struct {
	at    time.Time
	q     *store.Question
	issue *store.Issue
	goal  *plan.Goal
	id    string
	kind  kind
}

// buildInbox lists the inbox in order, with an issue an open question parks shown once, as the question.
func buildInbox(s Snapshot) []item {
	r := s.Report
	qs := slices.Clone(r.Questions)

	slices.SortStableFunc(qs, func(a, b store.Question) int {
		if c := b.AskedAt.Compare(a.AskedAt); c != 0 {
			return c
		}

		return int(b.ID - a.ID)
	})

	var out []item

	asked := map[string]bool{}

	for k := range qs {
		q := &qs[k]
		asked[q.IssueID] = true
		out = append(out, item{
			id: fmt.Sprintf("q%d", q.ID), kind: kindQuestion, q: q, issue: r.Graph.Issue(q.IssueID), at: q.AskedAt,
		})
	}

	waiting := slices.Clone(r.Waiting)
	slices.SortStableFunc(waiting, func(a, b store.Issue) int { return a.StateSince.Compare(b.StateSince) })

	for k := range waiting {
		if i := &waiting[k]; i.WaitOn == store.WaitHuman && !asked[i.ID] {
			out = append(out, item{id: "w" + i.ID, kind: kindWaiting, issue: i, at: i.StateSince})
		}
	}

	for k := range r.Followups {
		i := &r.Followups[k]
		out = append(out, item{id: "f" + i.ID, kind: kindFollowup, issue: i, at: i.StateSince})
	}

	for k := range r.AtRisk {
		g := &r.AtRisk[k]
		at := time.Time{}

		if g.Risk == plan.Late {
			at = g.DueEnd
		}

		out = append(out, item{id: "r" + g.Issue.ID, kind: kindRisk, goal: g, issue: g.Issue, at: at})
	}

	return out
}

func (it *item) title() string {
	if it.kind == kindQuestion {
		return it.q.Question
	}

	return it.issue.Title
}

func (it *item) state() string {
	switch it.kind {
	case kindQuestion:
		if it.issue != nil && it.issue.Status == store.StatusWaiting && it.issue.WaitOn == store.WaitHuman {
			return "parked"
		}

		return wordAsked
	case kindWaiting:
		return "wait:" + it.issue.WaitOn
	case kindFollowup:
		return "fired"
	case kindCount:
	case kindRisk:
	}

	if it.goal.Risk == plan.Unplanned {
		return "no work"
	}

	return string(it.goal.Risk)
}

func (it *item) due() string {
	if it.issue == nil {
		return missing
	}

	return dueLabel(it.issue.Due)
}

func (it *item) issueID() string {
	if it.issue == nil {
		return missing
	}

	return it.issue.ID
}

// Column widths of an inbox row's meta line.
var inboxCols = []int{8, 10, 4, 6}

func (m *Model) inboxRows() []row {
	now := m.snap.Report.Generated
	rows := make([]row, 0, len(m.items))

	for k := range m.items {
		it := &m.items[k]
		age := missing

		if !it.at.IsZero() {
			age = ago(now, it.at)
		}

		rows = append(rows, row{
			id: it.id, mark: kindGlyphs[it.kind], markFace: m.kindFace(it), title: it.title(),
			meta: metaLine(inboxCols, it.issueID(), it.state(), age, it.due()),
		})
	}

	return rows
}

func metaLine(widths []int, cells ...string) string {
	var b strings.Builder

	for k, c := range cells {
		if k > 0 {
			b.WriteString("  ")
		}

		if c == missing {
			c = ""
		}

		fmt.Fprintf(&b, "%-*s", widths[k], c)
	}

	return strings.TrimRight(b.String(), " ")
}

// counts is how many inbox items there are of each kind.
func counts(items []item) [kindCount]int {
	var n [kindCount]int

	for k := range items {
		n[items[k].kind]++
	}

	return n
}

// oldest is the item that has waited longest, among those with a known start.
func oldest(items []item) *item {
	var best *item

	for k := range items {
		it := &items[k]
		if it.at.IsZero() || it.kind == kindRisk {
			continue
		}

		if best == nil || it.at.Before(best.at) {
			best = it
		}
	}

	return best
}
