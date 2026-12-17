package tui

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/store"
)

// missing stands where a fact has no value yet, so a row keeps its columns when data lands.
const missing = "·"

const (
	hoursPerDay = 24
	etaWeek     = 6 * hoursPerDay * time.Hour
)

func ago(now, t time.Time) string {
	d := max(now.Sub(t), 0)

	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 2*hoursPerDay*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/hoursPerDay))
	}
}

// dueLabel names a YYYY-MM-DD due day, or missing.
func dueLabel(due string) string {
	d, err := time.Parse(time.DateOnly, due)
	if err != nil {
		return missing
	}

	return d.Format("Mon 02")
}

// etaLabel names when eta falls, up to the next etaStep so the label holds still between refreshes: the time alone
// today, the weekday and time within the week, and the date past that.
func etaLabel(now, eta time.Time, loc *time.Location) string {
	if eta.IsZero() {
		return missing
	}

	at := eta.Add(etaStep - time.Nanosecond).Truncate(etaStep).In(loc)

	switch {
	case sameDay(at, now.In(loc)):
		return at.Format("15:04")
	case eta.Sub(now) < etaWeek:
		return at.Format("Mon 15:04")
	}

	return at.Format("Mon Jan 2")
}

const etaStep = 5 * time.Minute

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()

	return ay == by && am == bm && ad == bd
}

// overLabel says how far past its due day a goal will land, in whole hours or days.
func overLabel(eta, dueEnd time.Time) string {
	d := eta.Sub(dueEnd)

	switch {
	case d <= 0:
		return ""
	case d < hoursPerDay*time.Hour:
		return fmt.Sprintf("%dh over", max(int(d.Hours()), 1))
	}

	return fmt.Sprintf("%dd over", int(d.Hours())/hoursPerDay)
}

// shortActor shortens a session id to what `tk status` shows.
func shortActor(s string) string {
	if strings.HasPrefix(s, "user:") || len(s) <= 12 {
		return s
	}

	return s[:8]
}

// holder names who holds an issue: the session, and the branch or worktree it works in.
func holder(i *store.Issue) string {
	if i.Assignee == "" {
		return missing
	}

	where := i.Branch
	if where == "" && i.Worktree != "" {
		where = path.Base(i.Worktree)
	}

	return strings.TrimSpace(shortActor(i.Assignee) + " " + where)
}

func orMissing(s string) string {
	if s == "" {
		return missing
	}

	return s
}
