package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

// Default list sizes and display widths for the view commands.
const (
	showHistoryN    = 50  // events shown by tk show
	defaultLogN     = 50  // events shown by tk log
	defaultReadyN   = 10  // issues shown by tk ready
	defaultSimilarN = 8   // samples shown by tk similar
	oldValueWidth   = 40  // truncation of the old value in "old -> new"
	valueWidth      = 60  // truncation of a new value or data field
	lineWidth       = 80  // truncation of a lone value
	basisWidth      = 100 // truncation of an estimate basis
)

// Keys shared by event data and tk where.
const (
	keyWorktree = "worktree"
	keyBranch   = "branch"
)

// localTime renders t in the reader's zone.
func localTime(t time.Time) time.Time {
	return t.Local() //nolint:gosmopolitan // output is for the local user, so their zone is intended
}

// line renders an issue on one line: id, priority, type, status, title, and
// time spent against the estimate.
func (a *app) line(i *store.Issue) string {
	status := string(i.Status)
	if i.Status == store.StatusWaiting && i.WaitOn != "" {
		status += ":" + i.WaitOn
	}

	var b strings.Builder

	fmt.Fprintf(&b, "%s  P%d %-10s %-16s %s", i.ID, i.Priority, i.Type, status, i.Title)

	act, wait := i.Elapsed(a.now())
	est := estimateText(i)

	switch {
	case est != "" && act+wait > 0:
		fmt.Fprintf(&b, "  [%s spent / est %s]", spentText(act, wait), est)
	case est != "":
		fmt.Fprintf(&b, "  [est %s]", est)
	case act+wait > 0:
		fmt.Fprintf(&b, "  [%s spent, no estimate]", spentText(act, wait))
	}

	if end, ok := plan.DueEnd(i.Due); ok {
		fmt.Fprintf(&b, "  due %s", dueText(end))
	}

	if t, err := plan.ParseTrigger(i.Until); err == nil && i.Status == store.StatusDeferred {
		fmt.Fprintf(&b, "  until %s", t.Text())
	}

	if len(i.Labels) > 0 {
		fmt.Fprintf(&b, "  #%s", strings.Join(i.Labels, " #"))
	}

	return b.String()
}

func estimateText(i *store.Issue) string {
	var parts []string

	if i.EstActiveMin != nil {
		parts = append(parts, plan.FormatMinutes(*i.EstActiveMin))
	}

	if i.EstWaitMin != nil {
		parts = append(parts, "+"+plan.FormatMinutes(*i.EstWaitMin)+" wait")
	}

	return strings.Join(parts, " ")
}

func spentText(act, wait int64) string {
	s := plan.FormatMinutes(plan.Minutes(act))
	if wait > 0 {
		s += " +" + plan.FormatMinutes(plan.Minutes(wait)) + " wait"
	}

	return s
}

func cmdShow(ctx context.Context, a *app, args []string) error {
	fs := a.flags("show", "<id> [--json]")
	asJSON := fs.Bool("json", false, "JSON output")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, 1, "tk show <id>"); err != nil {
		return err
	}

	id, err := a.resolve(ctx, pos[0])
	if err != nil {
		return err
	}

	issue, err := a.st.GetIssue(ctx, id)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	events, err := a.st.Events(ctx, store.EventFilter{IssueID: id, Limit: showHistoryN})
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if *asJSON {
		return a.json(map[string]any{"issue": issue, "events": events})
	}

	a.showText(ctx, &issue, events)

	return nil
}

func (a *app) showText(ctx context.Context, i *store.Issue, events []store.Event) {
	a.printf("%s\n", a.line(i))

	field := func(name, v string) {
		if v != "" {
			a.printf("  %-11s %s\n", name+":", strings.ReplaceAll(v, "\n", "\n              "))
		}
	}

	field("parent", i.Parent)
	field("assignee", shortActor(i.Assignee))
	field(keyWorktree, strings.TrimSpace(i.Worktree+" "+i.Branch))
	field("basis", i.EstBasis)
	field("description", i.Description)
	field("acceptance", i.Acceptance)
	field("notes", i.Notes)
	field("closed", i.CloseReason)

	if i.Handoff != nil {
		a.printf("%s", handoffText(i.Handoff, nil, a.now()))
	}

	for _, d := range i.Deps {
		switch d.Type { //nolint:exhaustive // the parent is printed above
		case store.DepBlocks:
			a.printf("  %-11s %s\n", "blocked by:", d.DependsOnID)
		case store.DepRelated, store.DepDiscoveredFrom:
			a.printf("  %-11s %s\n", string(d.Type)+":", d.DependsOnID)
		}
	}

	if g, err := a.graph(ctx, false); err == nil {
		for _, c := range g.Children(i.ID) {
			a.printf("  child:      %s\n", a.line(g.Issue(c)))
		}
	}

	for _, l := range i.Links {
		a.printf("  %-11s %s %s\n", l.Kind+":", l.URL, l.Title)
	}

	for _, c := range i.Comments {
		a.printf("  comment:    [%s %s] %s\n", localTime(c.CreatedAt).Format("01-02 15:04"), shortActor(c.Author),
			c.Text)
	}

	if len(events) > 0 {
		a.printf("  history:\n")

		for k := range events {
			e := &events[k]
			a.printf("    %s\n", eventText(e))
		}
	}
}

func eventText(e *store.Event) string {
	var b strings.Builder

	fmt.Fprintf(&b, "%s %-8s %-11s", localTime(e.TS).Format("01-02 15:04"), shortActor(e.Actor), e.Kind)

	if e.IssueID != "" {
		fmt.Fprintf(&b, " %s", e.IssueID)
	}

	switch {
	case e.OldValue != "" && e.NewValue != "":
		fmt.Fprintf(&b, " %s -> %s", trunc(e.OldValue, oldValueWidth), trunc(e.NewValue, valueWidth))
	case e.NewValue != "":
		fmt.Fprintf(&b, " %s", trunc(e.NewValue, lineWidth))
	case e.OldValue != "":
		fmt.Fprintf(&b, " (was %s)", trunc(e.OldValue, valueWidth))
	}

	for _, k := range []string{"field", "wait_on", "reason", "basis", "kind", "type"} {
		if v, ok := e.Data[k]; ok && v != "" {
			fmt.Fprintf(&b, " %s=%v", k, trunc(fmt.Sprint(v), valueWidth))
		}
	}

	return b.String()
}

func trunc(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}

	return s[:n-1] + "…"
}

func cmdList(ctx context.Context, a *app, args []string) error {
	fs := a.flags("list", "[flags]")
	status := fs.String("status", "", "comma-separated statuses (default: everything not closed)")
	typ := fs.String("t", "", "type")
	label := fs.String("l", "", "label")
	parent := fs.String("parent", "", "children of this id")
	all := fs.Bool("all", false, "every project, not just this one")
	closed := fs.Bool("closed", false, "include closed issues")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	f := store.Filter{Project: a.proj.Key, Label: *label}
	if *all {
		f.Project = ""
	}

	if err := a.fillFilter(ctx, &f, *status, *typ, *parent, *closed); err != nil {
		return err
	}

	issues, err := a.st.ListIssues(ctx, f)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if *asJSON {
		return a.json(nonNil(issues))
	}

	for k := range issues {
		a.printf("%s\n", a.line(&issues[k]))
	}

	return nil
}

func (a *app) fillFilter(ctx context.Context, f *store.Filter, status, typ, parent string, closed bool) error {
	if status != "" {
		for s := range strings.SplitSeq(status, ",") {
			st, err := store.ParseStatus(s)
			if err != nil {
				return err //nolint:wrapcheck // already wrapped
			}

			f.Statuses = append(f.Statuses, st)
		}
	} else if !closed {
		f.Statuses = []store.Status{store.StatusOpen, store.StatusInProgress, store.StatusWaiting, store.StatusDeferred}
	}

	if typ != "" {
		t, err := store.ParseType(typ)
		if err != nil {
			return err //nolint:wrapcheck // already wrapped
		}

		f.Type = t
	}

	if parent != "" {
		id, err := a.resolve(ctx, parent)
		if err != nil {
			return err
		}

		f.Parent = id
	}

	return nil
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}

	return v
}

func cmdReady(ctx context.Context, a *app, args []string) error {
	fs := a.flags("ready", "[-n 10] [--json]")
	n := fs.Int("n", defaultReadyN, "how many")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	a.reconcile(ctx, false)

	g, err := a.graph(ctx, false)
	if err != nil {
		return err
	}

	ready := g.Ready()
	if len(ready) > *n {
		ready = ready[:*n]
	}

	if *asJSON {
		return a.json(nonNil(ready))
	}

	if len(ready) == 0 {
		a.printf("nothing ready (see tk status for waiting and blocked work)\n")
	}

	for k := range ready {
		a.printf("%s\n", a.line(&ready[k]))
	}

	return nil
}

func cmdBlocked(ctx context.Context, a *app, args []string) error {
	fs := a.flags("blocked", "[--json]")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	g, err := a.graph(ctx, false)
	if err != nil {
		return err
	}

	blocked := g.BlockedIssues()
	if *asJSON {
		return a.json(nonNil(blocked))
	}

	for k := range blocked {
		a.printf("%s\n    blocked by: %s\n", a.line(&blocked[k]), strings.Join(g.OpenBlockers(blocked[k].ID), ", "))
	}

	return nil
}

func cmdSimilar(ctx context.Context, a *app, args []string) error {
	fs := a.flags("similar", "<id> [-n 8] [--all] [--json]")
	n := fs.Int("n", defaultSimilarN, "how many")
	all := fs.Bool("all", false, "search closed issues in every project")
	asJSON := fs.Bool("json", false, "JSON output")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, 1, "tk similar <id>"); err != nil {
		return err
	}

	id, err := a.resolve(ctx, pos[0])
	if err != nil {
		return err
	}

	target, err := a.st.GetIssue(ctx, id)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	g, err := a.graph(ctx, *all)
	if err != nil {
		return err
	}

	sims := g.Similar(&target, g.Issues, *n, a.now())
	cal := g.Calibrate(a.now())

	if *asJSON {
		return a.json(map[string]any{"similar": nonNil(sims), "calibration": cal})
	}

	if len(sims) == 0 {
		a.printf("no closed issues to compare with yet; estimate from first principles and say so in --basis\n")
	}

	for k := range sims {
		s := &sims[k]
		a.printf("%s\n", sampleText(s))
	}

	a.printf("%s\n", calibrationText(&cal))

	return nil
}

func sampleText(s *plan.Sample) string {
	est := "no estimate"

	if s.EstActive != nil {
		est = "est " + plan.FormatMinutes(*s.EstActive)
		if *s.EstActive > 0 && s.ActualActive > 0 {
			est += fmt.Sprintf(" (x%.1f)", float64(s.ActualActive)/float64(*s.EstActive))
		}
	}

	line := fmt.Sprintf("%s  %-10s actual %s active +%s wait, %s  %s", s.ID, s.Type,
		plan.FormatMinutes(s.ActualActive), plan.FormatMinutes(s.ActualWait), est, s.Title)

	if s.Basis != "" {
		line += "\n    basis: " + trunc(s.Basis, basisWidth)
	}

	return line
}

// calibrationText renders every factor with its sample count; one under
// plan.MinSamples samples does not apply yet.
func calibrationText(c *plan.Calibration) string {
	factor := func(name string, f float64, n int) string { return fmt.Sprintf("%s x%.2f (%d)", name, f, n) }

	active := make([]string, 0, len(c.ActiveByType)+1)
	active = append(active, factor("active", c.ActiveFactor, c.ActiveN))

	for _, t := range sortedKeys(c.ActiveByType) {
		active = append(active, factor(string(t), c.ActiveByType[t].Factor, c.ActiveByType[t].N))
	}

	wait := make([]string, 0, len(c.WaitByKind)+1)
	wait = append(wait, factor("wait", c.WaitFactor, c.WaitN))

	for _, k := range sortedKeys(c.WaitByKind) {
		wait = append(wait, factor(k, c.WaitByKind[k].Factor, c.WaitByKind[k].N))
	}

	var typical []string

	for _, k := range sortedKeys(c.TypicalWait) {
		t := c.TypicalWait[k]
		switch {
		case t.Seeded:
			typical = append(typical, fmt.Sprintf("%s %s (seed, %d)", k, plan.FormatMinutes(int(t.Min)), t.N))
		case t.Min > 0:
			typical = append(typical, fmt.Sprintf("%s %s (%d)", k, plan.FormatMinutes(int(t.Min)), t.N))
		}
	}

	return fmt.Sprintf("Calibration (applies at %d samples): %s; %s\nTypical waits: %s", plan.MinSamples,
		strings.Join(active, " · "), strings.Join(wait, " · "), strings.Join(typical, " · "))
}

func sortedKeys[K ~string, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	return keys
}

func cmdCalibrate(ctx context.Context, a *app, args []string) error {
	fs := a.flags("calibrate", "[--all] [--json]")
	all := fs.Bool("all", false, "every project")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	g, err := a.graph(ctx, *all)
	if err != nil {
		return err
	}

	var samples []plan.Sample

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Status == store.StatusClosed && i.Estimated() && g.Leaf(i) {
			samples = append(samples, plan.SampleOf(i, a.now()))
		}
	}

	cal := g.Calibrate(a.now())
	if *asJSON {
		return a.json(map[string]any{"calibration": cal, "samples": nonNil(samples)})
	}

	for k := range samples {
		s := &samples[k]
		a.printf("%s\n", sampleText(s))
	}

	a.printf("%s\n", calibrationText(&cal))

	return nil
}

func cmdLog(ctx context.Context, a *app, args []string) error {
	fs := a.flags("log", "[<id>] [-n 50] [--actor x] [--kind k] [--since 24h] [--all] [--json]")
	n := fs.Int("n", defaultLogN, "newest N events")
	actor := fs.String("actor", "", "only this actor (session id or user:name)")
	since := fs.String("since", "", "only events newer than this, e.g. 2h, 1d")
	all := fs.Bool("all", false, "every project")
	asJSON := fs.Bool("json", false, "JSON lines output")

	var kinds multi

	fs.Var(&kinds, "kind", "event kind (repeatable): created, claimed, status, closed, estimated, linked, asked, ...")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	f := store.EventFilter{Project: a.proj.Key, Actor: *actor, Kinds: kinds, Limit: *n}
	if *all {
		f.Project = ""
	}

	if len(pos) > 0 {
		if f.IssueID, err = a.resolve(ctx, pos[0]); err != nil {
			return err
		}
	}

	if *since != "" {
		m, err := plan.ParseMinutes(*since)
		if err != nil {
			return err //nolint:wrapcheck // already wrapped
		}

		f.Since = a.now().Add(-time.Duration(m) * time.Minute)
	}

	events, err := a.st.Events(ctx, f)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	enc := json.NewEncoder(a.env.Stdout)

	for k := range events {
		if *asJSON {
			if err := enc.Encode(events[k]); err != nil {
				return fmt.Errorf("writing json: %w", err)
			}

			continue
		}

		a.printf("%s\n", eventText(&events[k]))
	}

	return nil
}

func cmdSessions(ctx context.Context, a *app, args []string) error {
	fs := a.flags("sessions", "[--since 24h] [--all] [--json]")
	since := fs.String("since", "24h", "seen within")
	all := fs.Bool("all", false, "every project")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	m, err := plan.ParseMinutes(*since)
	if err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	key := a.proj.Key
	if *all {
		key = ""
	}

	sessions, err := a.st.Sessions(ctx, key, a.now().Add(-time.Duration(m)*time.Minute))
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if *asJSON {
		return a.json(nonNil(sessions))
	}

	for k := range sessions {
		s := &sessions[k]
		work, _ := a.st.ListIssues(ctx, store.Filter{ //nolint:errcheck // display only
			Assignee: s.ID, Statuses: []store.Status{store.StatusInProgress},
		})

		a.printf("%s  %s  %s\n", shortActor(s.ID), sessionState(s, len(work), a.now()),
			strings.TrimSpace(s.Worktree+" "+s.Branch))

		for k := range work {
			a.printf("    %s\n", a.line(&work[k]))
		}
	}

	return nil
}

// IdleAfter is how long without a tool call before a live session counts as
// idle.
const IdleAfter = 10 * time.Minute

func sessionState(s *store.Session, inProgress int, now time.Time) string {
	switch {
	case s.EndedAt != nil:
		return "ended " + plan.Ago(now, *s.EndedAt) + " ago"
	case now.Sub(s.LastSeen) > IdleAfter && inProgress > 0:
		return "IDLE with work in progress, last seen " + plan.Ago(now, s.LastSeen) + " ago"
	case now.Sub(s.LastSeen) > IdleAfter:
		return "idle " + plan.Ago(now, s.LastSeen)
	default:
		return "active"
	}
}

func cmdExport(ctx context.Context, a *app, args []string) error {
	fs := a.flags("export", "[--events] [--all]")
	events := fs.Bool("events", false, "export the event log instead of issues")
	all := fs.Bool("all", false, "every project")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	key := a.proj.Key
	if *all {
		key = ""
	}

	enc := json.NewEncoder(a.env.Stdout)

	if *events {
		evs, err := a.st.Events(ctx, store.EventFilter{Project: key, Limit: math.MaxInt})
		if err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}

		for k := range evs {
			if err := enc.Encode(evs[k]); err != nil {
				return fmt.Errorf("writing json: %w", err)
			}
		}

		return nil
	}

	issues, err := a.st.ListIssues(ctx, store.Filter{Project: key})
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	for k := range issues {
		full, err := a.st.GetIssue(ctx, issues[k].ID)
		if err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}

		if err := enc.Encode(full); err != nil {
			return fmt.Errorf("writing json: %w", err)
		}
	}

	return nil
}

func cmdWhere(_ context.Context, a *app, args []string) error {
	fs := a.flags("where", "[--json]")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	path, _ := store.DefaultPath() //nolint:errcheck // Open already succeeded with it
	info := map[string]string{
		"db": path, "project": a.proj.Key, "prefix": a.proj.Prefix, keyWorktree: a.proj.Worktree,
		keyBranch: a.proj.Branch, "actor": a.actor,
	}

	if *asJSON {
		return a.json(info)
	}

	for _, k := range []string{"db", "project", "prefix", keyWorktree, keyBranch, "actor"} {
		a.printf("%-9s %s\n", k+":", info[k])
	}

	return nil
}

func cmdInit(ctx context.Context, a *app, args []string) error {
	fs := a.flags("init", "[--prefix tk]")
	prefix := fs.String("prefix", "", "id prefix for new issues (default derived from the repo name)")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	proj, err := a.st.EnsureProject(ctx, a.proj.Key, *prefix, true)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	a.printf("project %s, prefix %s\n", proj.Key, proj.Prefix)

	return nil
}
