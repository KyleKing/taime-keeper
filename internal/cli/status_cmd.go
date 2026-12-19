package cli

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/checkout"
	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/report"
	"github.com/kyleking/taime-keeper/internal/store"
)

// leaseEnv names the variable that sets how long a session stays live, and keeps its claims,
// after its last hook or tk command.
const leaseEnv = "TK_LEASE"

const defaultLease = 30 * time.Minute

// goalShareEnv names the variable that sets the percent of the week meant for goals.
const goalShareEnv = "TK_GOAL_SHARE"

const defaultGoalShare = 70

func (a *app) goalShare() int {
	v := a.env.Getenv(goalShareEnv)
	if v == "" {
		return defaultGoalShare
	}

	n, err := strconv.Atoi(strings.TrimSuffix(v, "%"))
	if err != nil || n < 0 || n > 100 {
		a.warnf("%s=%q is not a percent from 0 to 100; using %d", goalShareEnv, v, defaultGoalShare)

		return defaultGoalShare
	}

	return n
}

func (a *app) lease() time.Duration {
	v := a.env.Getenv(leaseEnv)
	if v == "" {
		return defaultLease
	}

	m, err := plan.ParseMinutes(v)
	if err != nil || m < 1 {
		a.warnf("%s=%q is not a duration like 30m or 2h; using %s", leaseEnv, v,
			plan.FormatMinutes(int(defaultLease.Minutes())))

		return defaultLease
	}

	return time.Duration(m) * time.Minute
}

// slotsEnv names the environment variable that sets the least parallel agents the
// forecast counts on, for agents whose work tk cannot see (parked on CI, or claimed
// from one checkout).
const slotsEnv = "TK_SLOTS"

func inProgress(issues []store.Issue) int {
	n := 0

	for k := range issues {
		if issues[k].Status == store.StatusInProgress {
			n++
		}
	}

	return n
}

// configuredSlots answers TK_SLOTS, or 0 when it is unset or not a positive number.
func (a *app) configuredSlots() int {
	n, err := strconv.Atoi(a.env.Getenv(slotsEnv))
	if err != nil || n < 1 {
		return 0
	}

	return n
}

// releaseStaleClaims reopens, with a handoff, in-progress issues whose holder outlived its lease or
// ended; a reserved checkout's claims stay, since the person there fires no hooks.
func (a *app) releaseStaleClaims(ctx context.Context) (map[string]string, error) {
	held, err := a.st.ListIssues(ctx, store.Filter{
		Project: a.proj.Key, Statuses: []store.Status{store.StatusInProgress},
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	reserved, err := a.st.Reservations(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	held = slices.DeleteFunc(held, func(i store.Issue) bool {
		return checkout.Reserved(i.Worktree, reserved, a.now())
	})

	released := map[string]string{}

	for id, why := range a.staleClaims(ctx, held) {
		if err := a.release(ctx, id, why); err != nil {
			return nil, err
		}

		released[id] = why
	}

	return released, nil
}

// release reopens a lapsed claim and leaves the next session a handoff built from it.
func (a *app) release(ctx context.Context, id, why string) error {
	t := store.Transition{Status: store.StatusOpen, Reason: "claim released: " + why}

	i, err := a.st.SetStatus(ctx, a.actor, id, t)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	_, err = a.st.SetHandoff(ctx, a.actor, id, lapsedHandoff(&i, why, a.now()), nil)

	return err //nolint:wrapcheck // store errors carry context
}

// lapsedHandoff says who held the issue, where, and for how long, with its last comment as the next step.
func lapsedHandoff(i *store.Issue, why string, now time.Time) store.Handoff {
	where := strings.TrimSpace(i.Worktree + " " + i.Branch)
	if where == "" {
		where = "no checkout recorded"
	}

	h := store.Handoff{
		State: fmt.Sprintf("claim lapsed (%s): %s worked it %s in %s", why, shortActor(i.Assignee),
			plan.FormatMinutes(plan.Minutes(i.ActiveSec)), where),
		Next: "no comment was left; read tk show " + i.ID + " --history, then carry on or close it",
	}

	if n := len(i.Comments); n > 0 {
		c := i.Comments[n-1]
		h.Next = fmt.Sprintf("carry on from its last comment (%s, %s ago): %s", shortActor(c.Author),
			plan.Ago(now, c.CreatedAt), c.Text)
	}

	return h
}

func (a *app) staleClaims(ctx context.Context, held []store.Issue) map[string]string {
	byHolder := map[[2]string]string{}
	stale := map[string]string{}

	for k := range held {
		i := &held[k]
		if i.Assignee == a.actor && (i.Worktree == "" || i.Worktree == a.proj.Worktree) {
			continue
		}

		key := [2]string{i.Assignee, i.Worktree}

		why, seen := byHolder[key]
		if !seen {
			why = a.holderIdle(ctx, i)
			byHolder[key] = why
		}

		if why != "" {
			stale[i.ID] = why
		}
	}

	return stale
}

// holderIdle judges a claim by its checkout's activity when the session has run hooks there, because
// subagents share the coordinator's session id and would otherwise keep each other's claims live.
func (a *app) holderIdle(ctx context.Context, i *store.Issue) string {
	why := a.actorIdle(ctx, i.Assignee, i.StateSince)
	if why != "" || i.Worktree == "" {
		return why
	}

	seen, ok, err := a.st.WorktreeLastSeen(ctx, i.Assignee, i.Worktree)
	if err != nil || !ok {
		return ""
	}

	seen = latest(seen, i.StateSince)
	if a.now().Sub(seen) < a.lease() {
		return ""
	}

	return "no activity in " + filepath.Base(i.Worktree) + " for " + plan.Ago(a.now(), seen)
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}

	return a
}

func (a *app) report(ctx context.Context, slots int) (*report.Report, error) {
	released, err := a.releaseStaleClaims(ctx)
	if err != nil {
		return nil, err
	}

	return a.buildReport(ctx, slots, released)
}

// buildReport reads the plan without writing to it.
func (a *app) buildReport(ctx context.Context, slots int, released map[string]string) (*report.Report, error) {
	g, err := a.graph(ctx, false)
	if err != nil {
		return nil, err
	}

	now := a.now()
	r := &report.Report{
		Generated: now, Project: a.proj.Key, Counts: map[string]int{}, Holds: map[string][]string{},
		Released: released, Graph: g,
	}

	if r.Sessions, err = a.st.Sessions(ctx, a.proj.Key, now.Add(-a.lease())); err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	live := 0

	for k := range r.Sessions {
		if r.Sessions[k].EndedAt == nil {
			live++
		}
	}

	if slots <= 0 {
		slots = max(1, live, inProgress(g.Issues), a.configuredSlots())
	}

	r.Forecast = g.Forecast(now, slots)

	for k := range g.Issues {
		i := &g.Issues[k]
		r.Counts[string(i.Status)]++

		switch i.Status { //nolint:exhaustive // other statuses are only counted
		case store.StatusInProgress:
			r.InProgress = append(r.InProgress, *i)
			r.Holds[i.Assignee] = append(r.Holds[i.Assignee], i.ID)
		case store.StatusWaiting:
			r.Waiting = append(r.Waiting, *i)
		}
	}

	r.Goals, r.AtRisk = g.Goals(r.Forecast), g.AtRisk(r.Forecast)

	r.Ready, r.Blocked = g.Ready(), g.BlockedIssues()
	r.Followups, r.Deferred = g.FollowupsDue(), g.Deferred()
	r.Counts["ready"], r.Counts["blocked"] = len(r.Ready), len(r.Blocked)

	r.Checkouts = a.heldCheckouts(ctx)

	since := plan.WeekStart(now)

	activeAt, err := a.st.ActiveAt(ctx, a.proj.Key, since)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	r.Split = g.Split(since, now, activeAt, a.goalShare())

	r.Questions, err = a.st.Questions(ctx, store.QuestionFilter{Project: a.proj.Key, Open: true})

	return r, err //nolint:wrapcheck // store errors carry context
}

// defaultStatusRows is how many rows each tk status section shows.
const defaultStatusRows = 5

func cmdStatus(ctx context.Context, a *app, args []string) error {
	fs := a.flags("status", "[--full] [--slots N] [-n 5] [--json]")
	full := fs.Bool("full", false,
		"every milestone, the forecast, and the in-progress, waiting, ready, and blocked lists")
	slots := fs.Int("slots", 0, "parallel agents (default: most of live sessions, in-progress issues, TK_SLOTS)")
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
	r.PRs = a.board(ctx, prMaxAge)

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
func (a *app) summaryText(r *report.Report) string {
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
	a.humanText(&b, r)
	a.sessionsText(&b, r)
	a.checkoutsText(&b, r.Checkouts)
	followupsText(&b, r)

	f := r.Forecast
	pf("Work: %d in progress · %d waiting · %d ready · %d blocked", r.Counts["in_progress"], r.Counts["waiting"],
		r.Counts["ready"], r.Counts["blocked"])

	if f.Open > 0 {
		pf(" · all done %s", etaText(r.Generated, f.ETA))
	}

	pf("\n%s", splitText(&r.Split))

	if len(r.Merged) > 0 {
		pf("Closed %d issue(s) whose linked PRs all merged.\n", len(r.Merged))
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
func (*app) headerText(b *strings.Builder, r *report.Report) {
	fmt.Fprintf(b, "%s  (%s)\n", r.Project, localTime(r.Generated).Format("2006-01-02 15:04 MST"))

	for k := range r.AtRisk {
		g := &r.AtRisk[k]
		line := fmt.Sprintf("! %-15s %s  %s  due %s", strings.ToUpper(string(g.Risk)), g.Issue.ID,
			trunc(g.Issue.Title, goalTitleWidth), dueText(g.DueEnd))
		if g.Risk == plan.AtRisk {
			line += "  " + etaText(r.Generated, g.ETA)
		}

		fmt.Fprintln(b, line)
	}

	b.WriteString(prLine(r.PRs))
}

// questionWidth is how much of a question a status row shows; tk show <issue> has the rest.
const questionWidth = 100

// goalTitleWidth is how much of a goal's title a status row shows.
const goalTitleWidth = 48

func goalsText(b *strings.Builder, r *report.Report, goals []plan.Goal) {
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

// humanText writes what waits on the user: issues parked on a human, then
// each open question with its number.
func (*app) humanText(b *strings.Builder, r *report.Report) {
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

	fmt.Fprintf(b, "\nQuestions: %d open\n", len(r.Questions))

	for k := range r.Questions {
		q := &r.Questions[k]
		fmt.Fprintf(b, "  #%d %s %s  (asked %s ago)\n", q.ID, q.IssueID, trunc(q.Question, questionWidth),
			plan.Ago(r.Generated, q.AskedAt))
	}
}

// sessionsText writes each live session, then any other actor holding work,
// with what it holds, so an agent does not claim the same issue twice.
func (a *app) sessionsText(b *strings.Builder, r *report.Report) {
	listed := map[string]bool{}

	var rows []string

	for k := range r.Sessions {
		s := &r.Sessions[k]
		if s.EndedAt != nil {
			continue
		}

		listed[s.ID] = true
		rows = append(rows, a.holderText(r, s.ID, sessionState(s, len(r.Holds[s.ID]), r.Generated),
			strings.TrimSpace(s.Worktree+" "+s.Branch)))
	}

	for _, actor := range sortedKeys(r.Holds) {
		if !listed[actor] {
			rows = append(rows, a.holderText(r, actor, "no live session", ""))
		}
	}

	if len(rows) == 0 {
		return
	}

	fmt.Fprintf(b, "Sessions: %d\n%s", len(rows), strings.Join(rows, ""))
}

func (*app) holderText(r *report.Report, actor, state, where string) string {
	var b strings.Builder

	fmt.Fprintf(&b, "  %s  %s  %s\n", shortActor(actor), state, where)

	for _, id := range r.Holds[actor] {
		if i := r.Graph.Issue(id); i != nil {
			fmt.Fprintf(&b, "      holds %s  %s\n", i.ID, trunc(i.Title, goalTitleWidth))
		}
	}

	return b.String()
}

// followupsText writes one line for follow-ups that are due and issues set
// aside, when there are any.
func followupsText(b *strings.Builder, r *report.Report) {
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

	fmt.Fprintf(b, " · %d deferred (tk list -t followup)\n", len(r.Deferred))
}

// splitText writes this week's share of spent and planned time on goals, against the target.
func splitText(s *plan.Split) string {
	part := func(what string, m map[plan.Category]float64) string {
		share, ok := plan.GoalShare(m)
		if !ok {
			return "nothing " + what
		}

		return fmt.Sprintf("%s %s, %d%% goals", plan.FormatMinutes(int(m[plan.Goals]+m[plan.Maintenance])), what, share)
	}

	return fmt.Sprintf("This week: %s · %s (target %d%% goals, %d%% maintenance)\n", part("spent", s.SpentMin),
		part("planned", s.PlannedMin), s.GoalTarget, 100-s.GoalTarget) //nolint:mnd // percent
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

func (a *app) statusText(r *report.Report, n int) string {
	var b strings.Builder

	a.headerText(&b, r)
	goalsText(&b, r, r.Goals)
	a.humanText(&b, r)
	a.sessionsText(&b, r)
	fmt.Fprintf(&b, "%d open · %d in progress · %d waiting · %d ready · %d blocked · %d deferred · %d closed\n",
		r.Counts["open"], r.Counts["in_progress"], r.Counts["waiting"], r.Counts["ready"], r.Counts["blocked"],
		r.Counts["deferred"], r.Counts["closed"])
	fmt.Fprintf(&b, "%s\n%s", forecastText(r.Forecast), splitText(&r.Split))

	a.section(&b, "In progress", r.InProgress, n, func(i *store.Issue) string {
		where := i.Branch
		if where == "" {
			where = i.Worktree
		}

		return strings.TrimSpace("by " + shortActor(i.Assignee) + " in " + where)
	})
	a.section(&b, "Released stale claims", r.ReleasedIssues(), n, func(i *store.Issue) string {
		return r.Released[i.ID]
	})
	a.section(&b, "Closed: linked PRs merged", r.MergedIssues(), n, func(i *store.Issue) string {
		return r.Merged[i.ID]
	})
	a.section(&b, "Reopened: trigger fired", r.WokenIssues(), n, func(i *store.Issue) string {
		return r.Woken[i.ID]
	})
	a.section(&b, "Follow-ups due", r.Followups, n, func(i *store.Issue) string {
		if from := r.Graph.DiscoveredFrom(i.ID); from != "" {
			return "from " + from
		}

		return ""
	})
	a.section(&b, "Waiting", r.Waiting, n, func(i *store.Issue) string {
		return fmt.Sprintf("on %s for %s", i.WaitOn, plan.Ago(r.Generated, i.StateSince))
	})
	a.section(&b, "Ready", r.Ready, n, nil)
	a.section(&b, "Blocked", r.Blocked, n, func(i *store.Issue) string {
		return "by " + strings.Join(r.Graph.OpenBlockers(i.ID), ", ")
	})
	a.section(&b, "Deferred", r.DeferredIssues(), n, nil)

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
		bound = fmt.Sprintf("agent capacity binds (%d slot(s); --slots N or TK_SLOTS=N to change)", f.Slots)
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
