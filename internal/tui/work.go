package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/report"
	"github.com/kyleking/taime-keeper/internal/store"
)

type workSection int

// Sections of the Work tab, in the order the requested work runs.
const (
	secProgress workSection = iota
	secWaiting
	secReady
	secBlocked
	secDeferred
	secClosed
	secCount
)

var workHeads = [secCount]string{
	"In progress", "Waiting", "Ready", "Blocked", "Deferred and follow-ups", "Recently closed",
}

// ClosedShown is how many of the newest closed issues the Work tab lists once expanded.
const ClosedShown = 12

// closedToggleID is the id of the row that expands or collapses the recently closed section.
const closedToggleID = "closed-toggle"

// workItem is one issue of the Work tab and what its meta line adds to it.
type workItem struct {
	issue *store.Issue
	note  string
	sec   workSection
}

// buildWork lists the Work tab's issues by section, each in the order the plan asks for them.
func buildWork(r *report.Report) []workItem {
	var out []workItem

	add := func(sec workSection, note string, issues ...store.Issue) {
		for k := range issues {
			out = append(out, workItem{issue: &issues[k], sec: sec, note: note})
		}
	}

	add(secProgress, "", byStateSince(r.InProgress)...)
	add(secWaiting, "", byStateSince(r.Waiting)...)

	for k := range r.Ready {
		i := &r.Ready[k]
		if i.Type == store.TypeFollowup {
			out = append(out, workItem{issue: i, sec: secDeferred, note: followupNote(r, i)})
		} else {
			out = append(out, workItem{issue: i, sec: secReady})
		}
	}

	for k := range r.Blocked {
		i := &r.Blocked[k]
		out = append(out, workItem{issue: i, sec: secBlocked, note: "by " + joinList(r.Graph.OpenBlockers(i.ID))})
	}

	for k := range r.Deferred {
		d := &r.Deferred[k]
		out = append(out, workItem{issue: &d.Issue, sec: secDeferred, note: triggerNote(d)})
	}

	slices.SortStableFunc(out, func(a, b workItem) int { return int(a.sec) - int(b.sec) })

	return append(out, closedItems(r)...)
}

func byStateSince(in []store.Issue) []store.Issue {
	out := slices.Clone(in)
	slices.SortStableFunc(out, func(a, b store.Issue) int { return a.StateSince.Compare(b.StateSince) })

	return out
}

func followupNote(r *report.Report, i *store.Issue) string {
	if from := r.Graph.DiscoveredFrom(i.ID); from != "" {
		return "from " + from
	}

	return "follow-up"
}

func triggerNote(d *plan.Deferral) string {
	if d.Trigger == nil {
		return "reopen by hand"
	}

	return d.Trigger.Text()
}

// closedItems are the newest closed issues that carry work, newest first.
func closedItems(r *report.Report) []workItem {
	var closed []*store.Issue

	for k := range r.Graph.Issues {
		i := &r.Graph.Issues[k]
		if i.Status == store.StatusClosed && i.Type != store.TypeMilestone && i.ClosedAt != nil {
			closed = append(closed, i)
		}
	}

	slices.SortStableFunc(closed, func(a, b *store.Issue) int { return b.ClosedAt.Compare(*a.ClosedAt) })

	out := make([]workItem, 0, min(len(closed), ClosedShown))
	for _, i := range closed[:min(len(closed), ClosedShown)] {
		out = append(out, workItem{issue: i, sec: secClosed})
	}

	return out
}

// DetailIDs are the issues whose links and comments the Work tab shows.
func DetailIDs(r *report.Report) []string {
	items := buildWork(r)
	out := make([]string, 0, len(items))

	for k := range items {
		out = append(out, items[k].issue.ID)
	}

	return out
}

var workMarks = [secCount]string{"▸", "▒", "○", "✗", "◆", "✓"}

// Column widths of a Work row's meta line.
var workCols = []int{8, 10, 9, 6}

func (m *Model) workRows() []row {
	now := m.snap.Report.Generated
	rows := make([]row, 0, len(m.work)+1)
	counts := m.workCounts()
	prev := secCount

	for k := range m.work {
		w := &m.work[k]
		r := m.workRow(w, now)

		if w.sec == secClosed {
			if prev != secClosed {
				rows = append(rows, m.closedToggle(counts[secClosed]))
			}

			if !m.closedOpen {
				break
			}
		}

		if w.sec != prev && w.sec != secClosed {
			r.section, r.note = workHeads[w.sec], strconv.Itoa(counts[w.sec])
		}

		prev = w.sec
		rows = append(rows, r)
	}

	return rows
}

func (m *Model) closedToggle(n int) row {
	mark, title := "▸", fmt.Sprintf("Show the %d newest closed", n)

	if m.closedOpen {
		mark, title = "▾", "Hide closed"
	}

	return row{
		id: closedToggleID, mark: mark, markFace: m.st.skin.Muted, title: title, recede: true,
		section: workHeads[secClosed], note: strconv.Itoa(n),
	}
}

func (m *Model) workRow(w *workItem, now time.Time) row {
	i := w.issue
	mark, face := workMarks[w.sec], m.workFace(w.sec)

	if i.Type == store.TypeFollowup {
		mark = kindGlyphs[kindFollowup]
	}

	return row{
		id: i.ID, mark: mark, markFace: face, title: i.Title, recede: w.sec == secClosed,
		meta: workMeta(w, now),
	}
}

func (m *Model) workFace(s workSection) lipgloss.Style {
	sk := &m.st.skin

	switch s {
	case secProgress:
		return sk.Accent.Bold(true)
	case secWaiting:
		return sk.Warning
	case secReady:
		return sk.Body
	case secBlocked, secDeferred, secClosed, secCount:
	}

	return sk.Muted
}

func workMeta(w *workItem, now time.Time) string {
	i := w.issue
	active, wait := i.Elapsed(now)

	switch w.sec {
	case secProgress:
		return metaLine(workCols, i.ID, shortActor(i.Assignee), spent(active, i.EstActiveMin), dueLabel(i.Due))
	case secWaiting:
		return metaLine(workCols, i.ID, orMissing(i.WaitOn), plan.FormatMinutes(plan.Minutes(wait)), dueLabel(i.Due))
	case secReady:
		return metaLine(workCols, i.ID, fmt.Sprintf("P%d", i.Priority), estimateLabel(i), dueLabel(i.Due))
	case secClosed:
		return metaLine(workCols, i.ID, ago(now, *i.ClosedAt)+" ago", ratioLabel(i, now), "")
	case secBlocked, secDeferred, secCount:
	}

	return strings.TrimRight(i.ID+"  "+w.note, " ")
}

func spent(sec int64, est *int) string {
	s := plan.FormatMinutes(plan.Minutes(sec))
	if est == nil {
		return s
	}

	return s + "/" + plan.FormatMinutes(*est)
}

func estimateLabel(i *store.Issue) string {
	if i.EstActiveMin == nil && i.EstWaitMin == nil {
		return "no est"
	}

	return "est " + plan.FormatMinutes(minutesOf(i.EstActiveMin)+minutesOf(i.EstWaitMin))
}

func minutesOf(p *int) int {
	if p == nil {
		return 0
	}

	return *p
}

// ratioLabel is a closed issue's active time against its estimate, or the time itself without one.
func ratioLabel(i *store.Issue, now time.Time) string {
	active, _ := i.Elapsed(now)
	if i.EstActiveMin == nil || *i.EstActiveMin == 0 || active == 0 {
		return missing
	}

	return fmt.Sprintf("×%.1f", float64(plan.Minutes(active))/float64(*i.EstActiveMin))
}

// workCounts is how many issues each section holds.
func (m *Model) workCounts() [secCount]int {
	var n [secCount]int

	for k := range m.work {
		n[m.work[k].sec]++
	}

	return n
}

func (m *Model) selectedWork() *workItem {
	if m.tab != tabWork || m.sel[tabWork] == "" {
		return nil
	}

	for k := range m.work {
		if m.work[k].issue.ID == m.sel[tabWork] {
			return &m.work[k]
		}
	}

	return nil
}

// issueFull answers the issue with its links and comments when the snapshot carries them.
func (m *Model) issueFull(id string) *store.Issue {
	if i, ok := m.snap.Detail[id]; ok {
		return &i
	}

	return m.snap.Report.Graph.Issue(id)
}

// workChip is the Work tab's count: the issues not yet done.
func (m *Model) workChip() int {
	n := m.workCounts()

	return len(m.work) - n[secClosed]
}
