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
	Released map[string]string `json:"released_claims,omitempty"`
	// Merged maps a waiting issue closed because its linked PRs merged to the close reason.
	Merged map[string]string `json:"closed_merged,omitempty"`
	// Woken maps a deferred issue reopened because its trigger fired to why.
	Woken      map[string]string `json:"reopened_deferred,omitempty"`
	graph      *plan.Graph
	Project    string           `json:"project"`
	Goals      []plan.Goal      `json:"goals"`
	AtRisk     []plan.Goal      `json:"at_risk"`
	InProgress []store.Issue    `json:"in_progress"`
	Waiting    []store.Issue    `json:"waiting"`
	Ready      []store.Issue    `json:"ready"`
	Blocked    []store.Issue    `json:"blocked"`
	Questions  []store.Question `json:"open_questions"`
	Sessions   []store.Session  `json:"live_sessions"`
	Followups  []store.Issue    `json:"followups_due"`
	Deferred   []plan.Deferral  `json:"deferred"`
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
	}

	r.Goals, r.AtRisk = g.Goals(r.Forecast), g.AtRisk(r.Forecast)

	r.Ready, r.Blocked = g.Ready(), g.BlockedIssues()
	r.Followups, r.Deferred = g.FollowupsDue(), g.Deferred()
	r.Counts["ready"], r.Counts["blocked"] = len(r.Ready), len(r.Blocked)

	r.Questions, err = a.st.Questions(ctx, store.QuestionFilter{Project: a.proj.Key, Open: true})

	return r, err //nolint:wrapcheck // store errors carry context
}

func (r *report) releasedIssues() []store.Issue { return r.issuesIn(r.Released) }

func (r *report) mergedIssues() []store.Issue { return r.issuesIn(r.Merged) }

func (r *report) wokenIssues() []store.Issue { return r.issuesIn(r.Woken) }

func (r *report) deferredIssues() []store.Issue {
	out := make([]store.Issue, 0, len(r.Deferred))
	for k := range r.Deferred {
		out = append(out, r.Deferred[k].Issue)
	}

	return out
}

func (r *report) issuesIn(ids map[string]string) []store.Issue {
	var out []store.Issue

	for k := range r.graph.Issues {
		if _, ok := ids[r.graph.Issues[k].ID]; ok {
			out = append(out, r.graph.Issues[k])
		}
	}

	return out
}

// defaultStatusRows is how many rows each tk status section shows.
const defaultStatusRows = 5

func cmdStatus(ctx context.Context, a *app, args []string) error {
	fs := a.flags("status", "[--full] [--slots N] [-n 5] [--json]")
	full := fs.Bool("full", false,
		"every milestone, the forecast, and the in-progress, waiting, ready, and blocked lists")
	slots := fs.Int("slots", 0, "parallel agents (default: live sessions or in-progress claimers, min 1)")
	n := fs.Int("n", defaultStatusRows, "rows per section with --full")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	merged, woken := a.reconcile(ctx, true)

	r, err := a.report(ctx, *slots)
	if err != nil {
		return err
	}

	r.Merged, r.Woken = merged, woken

	switch {
	case *asJSON:
		return a.json(r)
	case *full:
		a.printf("%s", a.statusText(r, *n))
	default:
		a.printf("%s", a.summaryText(r))
	}

	return nil
}

// summaryText is the bare tk status: what is late or at risk, the top-level
// goals, and one line each for what waits on the user and the rest of the work.
func (a *app) summaryText(r *report) string {
	var b strings.Builder

	pf := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }

	a.headerText(&b, r)

	var top []plan.Goal

	for k := range r.Goals {
		if r.Goals[k].Depth == 0 {
			top = append(top, r.Goals[k])
		}
	}

	goalsText(&b, r, top)
	a.humanText(&b, r, false)
	followupsText(&b, r)

	f := r.Forecast
	pf("Work: %d in progress · %d waiting · %d ready · %d blocked", r.Counts["in_progress"], r.Counts["waiting"],
		r.Counts["ready"], r.Counts["blocked"])

	if f.Open > 0 {
		pf(" · all done %s", etaText(r.Generated, f.ETA))
	}

	pf("\n")

	if len(r.Merged) > 0 {
		pf("Closed %d waiting issue(s) whose linked PRs all merged.\n", len(r.Merged))
	}

	if len(r.Woken) > 0 {
		pf("Reopened %d deferred issue(s) whose trigger fired.\n", len(r.Woken))
	}

	if len(r.Released) > 0 {
		pf("Released %d stale claim(s).\n", len(r.Released))
	}

	pf("More: tk status --full\n")

	return b.String()
}

// headerText writes the project line and one line per late or at-risk issue.
func (*app) headerText(b *strings.Builder, r *report) {
	fmt.Fprintf(b, "%s  (%s)\n", r.Project, localTime(r.Generated).Format("2006-01-02 15:04"))

	for k := range r.AtRisk {
		g := &r.AtRisk[k]
		line := fmt.Sprintf("! %-15s %s  %s  due %s", strings.ToUpper(string(g.Risk)), g.Issue.ID,
			trunc(g.Issue.Title, goalTitleWidth), dueText(g.DueEnd))
		if g.Risk == plan.AtRisk {
			line += "  " + etaText(r.Generated, g.ETA)
		}

		fmt.Fprintln(b, line)
	}
}

// goalTitleWidth is how much of a goal's title a status row shows.
const goalTitleWidth = 48

func goalsText(b *strings.Builder, r *report, goals []plan.Goal) {
	if len(goals) == 0 {
		return
	}

	fmt.Fprintf(b, "\nGoals\n")

	for k := range goals {
		g := &goals[k]
		due := ""
		if !g.DueEnd.IsZero() {
			due = "due " + dueText(g.DueEnd)
		}

		eta := etaText(r.Generated, g.ETA)
		if !g.Planned() {
			eta = "no work tracked"
		}

		title := strings.Repeat("  ", g.Depth) + trunc(g.Issue.Title, goalTitleWidth-2*g.Depth)
		row := fmt.Sprintf("  %s  %-*s  %s %2d/%-2d  %-14s  %s", g.Issue.ID, goalTitleWidth, title,
			bar(g.DoneMin, g.TotalMin), g.Closed, g.Leaves, due, eta)

		if g.Risk != plan.OnTrack && g.Risk != plan.Unplanned {
			row += "  " + strings.ToUpper(string(g.Risk))
		}

		fmt.Fprintln(b, row)
	}

	fmt.Fprintln(b)
}

// humanText writes what waits on the user: issues parked on a human and open
// questions, as one line each, or in full.
func (*app) humanText(b *strings.Builder, r *report, full bool) {
	var ids []string

	for k := range r.Waiting {
		if r.Waiting[k].WaitOn == store.WaitHuman {
			ids = append(ids, r.Waiting[k].ID)
		}
	}

	fmt.Fprintf(b, "Waiting on you: %d", len(ids))

	if len(ids) > 0 {
		fmt.Fprintf(b, " · %s", strings.Join(ids, ", "))
	}

	fmt.Fprintf(b, "\nQuestions: %d open", len(r.Questions))

	if len(r.Questions) > 0 && !full {
		qs := make([]string, 0, len(r.Questions))
		for k := range r.Questions {
			qs = append(qs, fmt.Sprintf("#%d %s", r.Questions[k].ID, r.Questions[k].IssueID))
		}

		fmt.Fprintf(b, " · %s (tk questions)", strings.Join(qs, ", "))
	}

	fmt.Fprintln(b)

	if !full || len(r.Questions) == 0 {
		return
	}

	fmt.Fprintf(b, "  answer with: tk answer <n> \"...\"\n")

	for k := range r.Questions {
		q := &r.Questions[k]
		fmt.Fprintf(b, "  #%d %s %s  (asked %s ago)\n", q.ID, q.IssueID, q.Question, plan.Ago(r.Generated, q.AskedAt))
	}
}

// followupsText writes one line for follow-ups that are due and issues set
// aside, when there are any.
func followupsText(b *strings.Builder, r *report) {
	if len(r.Followups) == 0 && len(r.Deferred) == 0 {
		return
	}

	ids := make([]string, 0, len(r.Followups))
	for k := range r.Followups {
		ids = append(ids, r.Followups[k].ID)
	}

	fmt.Fprintf(b, "Follow-ups: %d due", len(ids))

	if len(ids) > 0 {
		fmt.Fprintf(b, " · %s", strings.Join(ids, ", "))
	}

	fmt.Fprintf(b, " · %d deferred (tk followup)\n", len(r.Deferred))
}

// etaWeek is how far ahead an ETA still reads well as a weekday and time.
const etaWeek = 6 * 24 * time.Hour

func etaText(now, eta time.Time) string {
	if eta.Sub(now) < etaWeek {
		return "ETA " + localTime(eta).Format("Mon 15:04")
	}

	return "ETA " + localTime(eta).Format("Mon Jan 2")
}

// dueText names the due day from the end of that day.
func dueText(end time.Time) string { return end.Add(-time.Minute).Format("Mon Jan 2") }

func (a *app) statusText(r *report, n int) string {
	var b strings.Builder

	a.headerText(&b, r)
	goalsText(&b, r, r.Goals)
	a.humanText(&b, r, true)
	fmt.Fprintf(&b, "%d open · %d in progress · %d waiting · %d ready · %d blocked · %d deferred · %d closed\n",
		r.Counts["open"], r.Counts["in_progress"], r.Counts["waiting"], r.Counts["ready"], r.Counts["blocked"],
		r.Counts["deferred"], r.Counts["closed"])
	fmt.Fprintf(&b, "%s\n", forecastText(r.Forecast))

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
	a.section(&b, "Closed: linked PRs merged", r.mergedIssues(), n, func(i *store.Issue) string {
		return r.Merged[i.ID]
	})
	a.section(&b, "Reopened: trigger fired", r.wokenIssues(), n, func(i *store.Issue) string {
		return r.Woken[i.ID]
	})
	a.section(&b, "Follow-ups due", r.Followups, n, func(i *store.Issue) string {
		if from := r.graph.DiscoveredFrom(i.ID); from != "" {
			return "from " + from
		}

		return ""
	})
	a.section(&b, "Waiting", r.Waiting, n, func(i *store.Issue) string {
		return fmt.Sprintf("on %s for %s", i.WaitOn, plan.Ago(r.Generated, i.StateSince))
	})
	a.section(&b, "Ready", r.Ready, n, nil)
	a.section(&b, "Blocked", r.Blocked, n, func(i *store.Issue) string {
		return "by " + strings.Join(r.graph.OpenBlockers(i.ID), ", ")
	})
	a.section(&b, "Deferred", r.deferredIssues(), n, nil)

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
			if s := extra(&issues[k]); s != "" {
				fmt.Fprintf(b, "      %s\n", s)
			}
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

	s += "\n" + calibrationText(&f.Calibration)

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
