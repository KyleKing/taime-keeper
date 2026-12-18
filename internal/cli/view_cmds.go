package cli

import (
	"context"
	"encoding/json"
	"flag"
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
	showHistoryN    = 50  // events shown by tk show --history
	defaultReadyN   = 10  // issues shown by tk list --ready
	defaultSimilarN = 8   // samples shown by tk show --similar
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

type showOpts struct {
	since   string
	kinds   multi
	n       int
	asJSON  bool
	similar bool
	history bool
	all     bool
}

func (o *showOpts) bind(fs *flag.FlagSet) {
	fs.BoolVar(&o.asJSON, "json", false, "JSON output")
	fs.BoolVar(&o.similar, "similar", false, "closed issues like this one: estimate vs actual, and calibration")
	fs.BoolVar(&o.all, "all", false, "with --similar: search closed issues in every project")
	fs.BoolVar(&o.history, "history", false, "the issue's event history instead of its details")
	fs.StringVar(&o.since, "since", "", "with --history: only events newer than this, e.g. 2h, 1d")
	fs.Var(&o.kinds, "kind", "with --history: event kind (repeatable), e.g. closed, estimated, linked")
	fs.IntVar(&o.n, "n", 0, "how many samples (--similar, default 8) or events (--history, default 50)")
}

func (o *showOpts) check() error {
	switch {
	case o.similar && o.history:
		return fmt.Errorf("%w: --similar and --history are separate views", ErrUsage)
	case o.all && !o.similar:
		return fmt.Errorf("%w: --all needs --similar", ErrUsage)
	case (o.since != "" || len(o.kinds) > 0) && !o.history:
		return fmt.Errorf("%w: --since and --kind need --history", ErrUsage)
	}

	return nil
}

func cmdShow(ctx context.Context, a *app, args []string) error {
	fs := a.flags("show", "<id> [--similar [-n 8] [--all] | --history [--since 2h] [--kind k] [-n 50]] [--json]")

	var o showOpts

	o.bind(fs)

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, "tk show <id>"); err != nil {
		return err
	}

	if err := o.check(); err != nil {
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

	switch {
	case o.similar:
		return a.showSimilar(ctx, &issue, &o)
	case o.history:
		return a.showHistory(ctx, &issue, &o)
	}

	qs, err := a.st.Questions(ctx, store.QuestionFilter{Project: a.proj.Key, Open: true})
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	qs = slices.DeleteFunc(qs, func(q store.Question) bool { return q.IssueID != issue.ID })

	if o.asJSON {
		return a.json(map[string]any{"issue": issue, "open_questions": nonNil(qs)})
	}

	a.showText(ctx, &issue)

	for k := range qs {
		a.printf("  question:   #%d (asked %s ago) %s\n", qs[k].ID, plan.Ago(a.now(), qs[k].AskedAt),
			strings.ReplaceAll(qs[k].Question, "\n", "\n              "))
	}

	return nil
}

func (a *app) showSimilar(ctx context.Context, target *store.Issue, o *showOpts) error {
	n := o.n
	if n == 0 {
		n = defaultSimilarN
	}

	g, err := a.graph(ctx, o.all)
	if err != nil {
		return err
	}

	sims := g.Similar(target, g.Issues, n, a.now())
	cal := g.Calibrate(a.now())

	if o.asJSON {
		return a.json(map[string]any{"similar": nonNil(sims), "calibration": cal})
	}

	if len(sims) == 0 {
		a.printf("no closed issues to compare with yet; estimate from first principles and say so in --basis\n")
	}

	for k := range sims {
		a.printf("%s\n", sampleText(&sims[k]))
	}

	a.printf("%s\n", calibrationText(&cal))

	return nil
}

func (a *app) showHistory(ctx context.Context, issue *store.Issue, o *showOpts) error {
	f := store.EventFilter{IssueID: issue.ID, Kinds: o.kinds, Limit: o.n}
	if f.Limit == 0 {
		f.Limit = showHistoryN
	}

	var err error
	if f.Since, err = a.sinceTime(o.since); err != nil {
		return err
	}

	events, err := a.st.Events(ctx, f)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if o.asJSON {
		return a.json(map[string]any{"issue": issue, "events": nonNil(events)})
	}

	a.printf("%s\n", a.line(issue))

	for k := range events {
		a.printf("  %s\n", eventText(&events[k]))
	}

	return nil
}

func (a *app) sinceTime(since string) (time.Time, error) {
	if since == "" {
		return time.Time{}, nil
	}

	m, err := plan.ParseMinutes(since)
	if err != nil {
		return time.Time{}, err //nolint:wrapcheck // already wrapped
	}

	return a.now().Add(-time.Duration(m) * time.Minute), nil
}

func (a *app) showText(ctx context.Context, i *store.Issue) {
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
	r := []rune(s)
	if len(r) <= n {
		return s
	}

	return string(r[:n-1]) + "…"
}

type listOpts struct {
	status, typ, label, parent string
	n                          int
	all, closed, asJSON        bool
	ready, blocked             bool
}

func (o *listOpts) bind(fs *flag.FlagSet) {
	fs.StringVar(&o.status, "status", "", "comma-separated statuses (default: everything not closed)")
	fs.StringVar(&o.typ, "t", "", "type (-t followup lists follow-ups with what they wait for)")
	fs.StringVar(&o.label, "l", "", "label")
	fs.StringVar(&o.parent, "parent", "", "children of this id")
	fs.IntVar(&o.n, "n", 0, "at most this many (default 10 with --ready, otherwise all)")
	fs.BoolVar(&o.all, "all", false, "every project, not just this one")
	fs.BoolVar(&o.closed, "closed", false, "include closed issues")
	fs.BoolVar(&o.asJSON, "json", false, "JSON output")
	fs.BoolVar(&o.ready, "ready", false, "only open, unblocked, workable issues, by priority")
	fs.BoolVar(&o.blocked, "blocked", false, "only issues with open blockers, and what blocks them")
}

func cmdList(ctx context.Context, a *app, args []string) error {
	fs := a.flags("list", "[--ready | --blocked] [--status s] [-t type] [-l label] [--parent id] [-n N] [--json]")

	var o listOpts

	o.bind(fs)

	if _, err := parse(fs, args); err != nil {
		return err
	}

	if o.ready && o.blocked {
		return fmt.Errorf("%w: --ready and --blocked are separate views", ErrUsage)
	}

	if o.ready || o.typ == string(store.TypeFollowup) {
		a.reconcile(ctx, false)
	}

	f := store.Filter{Project: a.proj.Key, Label: o.label}
	if o.all {
		f.Project = ""
	}

	if err := a.fillFilter(ctx, &f, o.status, o.typ, o.parent, o.closed); err != nil {
		return err
	}

	issues, err := a.st.ListIssues(ctx, f)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	g, err := a.graph(ctx, o.all)
	if err != nil {
		return err
	}

	issues = o.narrow(g, issues)

	if o.asJSON {
		return a.json(nonNil(issues))
	}

	if o.ready {
		a.printf("%s", prLine(a.board(ctx, prMaxAge)))
	}

	a.listText(g, issues, &o)

	return nil
}

func (o *listOpts) narrow(g *plan.Graph, issues []store.Issue) []store.Issue {
	var view []store.Issue

	switch {
	case o.ready:
		view = g.Ready()
	case o.blocked:
		view = g.BlockedIssues()
	}

	if o.ready || o.blocked {
		listed := make(map[string]bool, len(issues))
		for k := range issues {
			listed[issues[k].ID] = true
		}

		issues = slices.DeleteFunc(view, func(i store.Issue) bool { return !listed[i.ID] })
	}

	n := o.n
	if n == 0 && o.ready {
		n = defaultReadyN
	}

	if n > 0 && len(issues) > n {
		issues = issues[:n]
	}

	return issues
}

func (a *app) listText(g *plan.Graph, issues []store.Issue, o *listOpts) {
	if o.ready && len(issues) == 0 {
		a.printf("nothing ready (see tk status for waiting and blocked work)\n")
	}

	for k := range issues {
		i := &issues[k]
		a.printf("%s", a.line(i))

		switch {
		case o.blocked:
			a.printf("\n    blocked by: %s", strings.Join(g.OpenBlockers(i.ID), ", "))
		case i.Type == store.TypeFollowup:
			if from := g.DiscoveredFrom(i.ID); from != "" {
				a.printf("  (from %s)", from)
			}
		}

		a.printf("\n")
	}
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
	fs := a.flags("export", "[--all] [--events [--since 24h] [--kind k] [--actor x]]")
	events := fs.Bool("events", false, "export the event log instead of issues")
	all := fs.Bool("all", false, "every project")
	since := fs.String("since", "", "with --events: only events newer than this, e.g. 2h, 1d")
	actor := fs.String("actor", "", "with --events: only this actor (session id or user:name)")

	var kinds multi

	fs.Var(&kinds, "kind", "with --events: event kind (repeatable), e.g. closed, estimated, linked")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	key := a.proj.Key
	if *all {
		key = ""
	}

	if !*events {
		if *since != "" || *actor != "" || len(kinds) > 0 {
			return fmt.Errorf("%w: --since, --actor, and --kind need --events", ErrUsage)
		}

		return a.exportIssues(ctx, key)
	}

	f := store.EventFilter{Project: key, Actor: *actor, Kinds: kinds, Limit: math.MaxInt}

	var err error
	if f.Since, err = a.sinceTime(*since); err != nil {
		return err
	}

	evs, err := a.st.Events(ctx, f)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	enc := json.NewEncoder(a.env.Stdout)

	for k := range evs {
		if err := enc.Encode(evs[k]); err != nil {
			return fmt.Errorf("writing json: %w", err)
		}
	}

	return nil
}

func (a *app) exportIssues(ctx context.Context, project string) error {
	issues, err := a.st.ListIssues(ctx, store.Filter{Project: project})
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	enc := json.NewEncoder(a.env.Stdout)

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
