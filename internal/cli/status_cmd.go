package cli

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

// report is everything tk status shows, computed once for text, JSON, the
// SessionStart briefing, and forecast snapshots.
type report struct {
	Generated time.Time      `json:"generated"`
	Forecast  *plan.Forecast `json:"forecast"`
	Counts    map[string]int `json:"counts"`
	// Released maps an issue whose claim was just released to why its holder looked gone.
	Released   map[string]string `json:"released_claims,omitempty"`
	graph      *plan.Graph
	Project    string           `json:"project"`
	Milestones []plan.Progress  `json:"milestones"`
	InProgress []store.Issue    `json:"in_progress"`
	Waiting    []store.Issue    `json:"waiting"`
	Ready      []store.Issue    `json:"ready"`
	Blocked    []store.Issue    `json:"blocked"`
	Questions  []store.Question `json:"open_questions"`
	Sessions   []store.Session  `json:"live_sessions"`
}

// liveWindow is how recently a session must have been seen to count as a
// parallel slot.
const liveWindow = 30 * time.Minute

// claimHolders counts the distinct (actor, checkout) pairs holding in-progress
// work, so subagents sharing one session still count when they work apart.
func claimHolders(issues []store.Issue) int {
	type holder struct{ actor, worktree string }

	held := map[holder]bool{}

	for k := range issues {
		if i := &issues[k]; i.Status == store.StatusInProgress {
			held[holder{i.Assignee, i.Worktree}] = true
		}
	}

	return len(held)
}

// releaseStaleClaims reopens in-progress issues whose holder has not touched tk
// within liveWindow, or whose session ended, so a finished agent stops holding
// a parallel slot. It answers why each one was released.
func (a *app) releaseStaleClaims(ctx context.Context) (map[string]string, error) {
	held, err := a.st.ListIssues(ctx, store.Filter{
		Project: a.proj.Key, Statuses: []store.Status{store.StatusInProgress},
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	released := map[string]string{}

	for id, why := range a.staleClaims(ctx, held) {
		t := store.Transition{Status: store.StatusOpen, Reason: "claim released: " + why}
		if _, err := a.st.SetStatus(ctx, a.actor, id, t); err != nil {
			return nil, err //nolint:wrapcheck // store errors carry context
		}

		released[id] = why
	}

	return released, nil
}

func (a *app) staleClaims(ctx context.Context, held []store.Issue) map[string]string {
	now := a.now()
	byHolder := map[string]string{}
	stale := map[string]string{}

	for k := range held {
		i := &held[k]
		if i.Assignee == a.actor {
			continue
		}

		why, seen := byHolder[i.Assignee]
		if !seen {
			why = a.holderIdle(ctx, i, now)
			byHolder[i.Assignee] = why
		}

		if why != "" {
			stale[i.ID] = why
		}
	}

	return stale
}

func (a *app) holderIdle(ctx context.Context, i *store.Issue, now time.Time) string {
	last, _ := a.st.LastEventAt(ctx, i.Assignee) //nolint:errcheck // an unreadable log reads as no activity

	if sess, err := a.st.GetSession(ctx, i.Assignee); err == nil {
		if sess.EndedAt != nil {
			return "session ended " + plan.Ago(now, *sess.EndedAt) + " ago"
		}

		last = latest(last, sess.LastSeen)
	}

	if last.IsZero() {
		last = i.StateSince
	}

	if now.Sub(last) < liveWindow {
		return ""
	}

	return "no activity for " + plan.Ago(now, last)
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}

	return a
}

func (a *app) report(ctx context.Context, slots int) (*report, error) {
	released, err := a.releaseStaleClaims(ctx)
	if err != nil {
		return nil, err
	}

	g, err := a.graph(ctx, false)
	if err != nil {
		return nil, err
	}

	now := a.now()
	r := &report{Generated: now, Project: a.proj.Key, Counts: map[string]int{}, Released: released, graph: g}

	if r.Sessions, err = a.st.Sessions(ctx, a.proj.Key, now.Add(-liveWindow)); err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	live := 0

	for k := range r.Sessions {
		if r.Sessions[k].EndedAt == nil {
			live++
		}
	}

	if slots <= 0 {
		slots = max(1, live, claimHolders(g.Issues))
	}

	r.Forecast = g.Forecast(now, slots)

	for k := range g.Issues {
		i := &g.Issues[k]
		r.Counts[string(i.Status)]++

		switch i.Status { //nolint:exhaustive // other statuses are only counted
		case store.StatusInProgress:
			r.InProgress = append(r.InProgress, *i)
		case store.StatusWaiting:
			r.Waiting = append(r.Waiting, *i)
		}

		if i.Type == store.TypeMilestone && i.Status != store.StatusClosed {
			r.Milestones = append(r.Milestones, g.Progress(i.ID, r.Forecast))
		}
	}

	r.Ready, r.Blocked = g.Ready(), g.BlockedIssues()
	r.Counts["ready"], r.Counts["blocked"] = len(r.Ready), len(r.Blocked)

	r.Questions, err = a.st.Questions(ctx, store.QuestionFilter{Project: a.proj.Key, Open: true})

	return r, err //nolint:wrapcheck // store errors carry context
}

func (r *report) releasedIssues() []store.Issue {
	var out []store.Issue

	for k := range r.graph.Issues {
		if _, ok := r.Released[r.graph.Issues[k].ID]; ok {
			out = append(out, r.graph.Issues[k])
		}
	}

	return out
}

// defaultStatusRows is how many rows each tk status section shows.
const defaultStatusRows = 5

func cmdStatus(ctx context.Context, a *app, args []string) error {
	fs := a.flags("status", "[--slots N] [-n 5] [--json]")
	slots := fs.Int("slots", 0, "parallel agents (default: live sessions or in-progress claimers, min 1)")
	n := fs.Int("n", defaultStatusRows, "rows per section")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	r, err := a.report(ctx, *slots)
	if err != nil {
		return err
	}

	if *asJSON {
		return a.json(r)
	}

	a.printf("%s", a.statusText(r, *n))

	return nil
}

func (a *app) statusText(r *report, n int) string {
	var b strings.Builder

	f := r.Forecast
	pf := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }

	pf("%s  (%s)\n", r.Project, localTime(r.Generated).Format("2006-01-02 15:04"))
	pf("%d open · %d in progress · %d waiting · %d ready · %d blocked · %d deferred · %d closed\n",
		r.Counts["open"], r.Counts["in_progress"], r.Counts["waiting"], r.Counts["ready"], r.Counts["blocked"],
		r.Counts["deferred"], r.Counts["closed"])
	pf("%s\n", forecastText(f))

	if len(r.Milestones) > 0 {
		pf("\nMilestones\n")

		for _, m := range r.Milestones {
			pf("  %s  %s  %s %d/%d  left %s +%s wait  done in ~%s\n", m.Issue.ID, m.Issue.Title,
				bar(m.DoneMin, m.TotalMin), m.Closed, m.Leaves, plan.FormatMinutes(int(m.ActiveMin)),
				plan.FormatMinutes(int(m.WaitMin)), plan.FormatMinutes(int(m.FinishInMin)))
		}
	}

	a.section(&b, "In progress", r.InProgress, n, func(i *store.Issue) string {
		where := i.Branch
		if where == "" {
			where = i.Worktree
		}

		return strings.TrimSpace("by " + shortActor(i.Assignee) + " in " + where)
	})
	a.section(&b, "Released stale claims", r.releasedIssues(), n, func(i *store.Issue) string {
		return r.Released[i.ID]
	})
	a.section(&b, "Waiting", r.Waiting, n, func(i *store.Issue) string {
		return fmt.Sprintf("on %s for %s", i.WaitOn, plan.Ago(r.Generated, i.StateSince))
	})
	a.section(&b, "Ready", r.Ready, n, nil)
	a.section(&b, "Blocked", r.Blocked, n, func(i *store.Issue) string {
		return "by " + strings.Join(r.graph.OpenBlockers(i.ID), ", ")
	})

	if len(r.Questions) > 0 {
		pf("\nOpen questions (answer with: tk answer <n> \"...\")\n")

		for k := range r.Questions {
			q := &r.Questions[k]
			pf("  #%d %s %s  (asked %s ago)\n", q.ID, q.IssueID, q.Question, plan.Ago(r.Generated, q.AskedAt))
		}
	}

	return b.String()
}

func (a *app) section(b *strings.Builder, title string, issues []store.Issue, n int, extra func(*store.Issue) string) {
	if len(issues) == 0 {
		return
	}

	fmt.Fprintf(b, "\n%s\n", title)

	for k := range issues {
		if k == n {
			fmt.Fprintf(b, "  … %d more\n", len(issues)-n)

			break
		}

		fmt.Fprintf(b, "  %s\n", a.line(&issues[k]))

		if extra != nil {
			fmt.Fprintf(b, "      %s\n", extra(&issues[k]))
		}
	}
}

func forecastText(f *plan.Forecast) string {
	if f.Open == 0 {
		return "Forecast: nothing left open."
	}

	bound := "critical path binds"
	if f.ParallelMin > f.CriticalMin {
		bound = fmt.Sprintf("agent capacity binds (%d slot(s))", f.Slots)
	}

	s := fmt.Sprintf("Forecast: %s agent work + %s waiting left · critical path %s · ETA %s (in %s; %s)",
		plan.FormatMinutes(int(math.Round(f.ActiveMin))), plan.FormatMinutes(int(math.Round(f.WaitMin))),
		plan.FormatMinutes(int(math.Round(f.CriticalMin))), localTime(f.ETA).Format("Mon 15:04"),
		plan.FormatMinutes(int(math.Round(f.ParallelMin))), bound)

	c := f.Calibration
	if c.ActiveN >= plan.MinSamples || c.WaitN >= plan.MinSamples {
		s += fmt.Sprintf("\nCalibrated: active x%.2f (%d), wait x%.2f (%d)", c.ActiveFactor, c.ActiveN,
			c.WaitFactor, c.WaitN)
	} else {
		s += fmt.Sprintf("\nUncalibrated: %d/%d closed estimates so far", c.ActiveN, plan.MinSamples)
	}

	if f.Unestimated > 0 {
		s += fmt.Sprintf("\n%d of %d open leaves unestimated (counted at %s each)", f.Unestimated, f.Open,
			plan.FormatMinutes(int(f.FillMin)))
	}

	return s
}

func bar(done, total float64) string {
	const width = 10

	filled := 0
	if total > 0 {
		filled = int(math.Round(done / total * width))
	}

	return "[" + strings.Repeat("#", filled) + strings.Repeat(".", max(0, width-filled)) + "]"
}

// snapshot appends the current forecast to the event log so burndown and
// forecast drift can be replayed later.
func (a *app) snapshot(ctx context.Context, trigger string) {
	r, err := a.report(ctx, 0)
	if err != nil {
		return
	}

	f := r.Forecast

	_ = a.st.RecordEvent(ctx, store.Event{ //nolint:errcheck // a missed snapshot is not worth failing a command
		Project: a.proj.Key, Actor: a.actor, Kind: "snapshot", NewValue: trigger,
		Data: map[string]any{
			"open_leaves": f.Open, "closed": r.Counts["closed"], "remaining_active_min": math.Round(f.ActiveMin),
			"remaining_wait_min": math.Round(f.WaitMin), "critical_path_min": math.Round(f.CriticalMin),
			"projected_min": math.Round(f.ParallelMin), "eta": f.ETA, "slots": f.Slots,
			"unestimated": f.Unestimated, "active_factor": f.Calibration.ActiveFactor,
		},
	})
}
