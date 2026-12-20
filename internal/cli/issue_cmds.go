package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

const newUsage = "start new work ahead of open PRs; say which: " + newReasons

const dueUsage = "the day it should be done by: YYYY-MM-DD or a weekday (fri is the next Friday, today included)"

func cmdCreate(ctx context.Context, a *app, args []string) error {
	fs := a.flags("create", `"title" [flags]`)
	typ := fs.String("t", "goal", "type: milestone, goal, checkpoint, bug, chore, followup")
	prio := fs.String("p", "2", "priority 0-4 (0 highest)")
	fs.StringVar(prio, "priority", "2", "same as -p")
	desc := fs.String("d", "", "description")
	acc := fs.String("acceptance", "", "acceptance criteria")
	parent := fs.String("parent", "", "parent milestone or goal id")
	active := fs.String("active", "", "estimated active (agent/machine) time, e.g. 45m, 2h")
	wait := fs.String("wait", "", "estimated wait time (review, CI, human), e.g. 4h")
	basis := fs.String("basis", "", "why the estimate: which similar issues, faster or slower and why")
	due := fs.String("due", "", dueUsage)
	asJSON := fs.Bool("json", false, "print the issue as JSON")
	quiet := fs.Bool("q", false, "print only the id")
	start := a.startFlags(fs)
	from := fs.String("from", "", "followup only: the issue id or URL it came out of")
	until := fs.String("until", "", "followup only: "+untilUsage)

	var labels, blockedBy, related, discoveredFrom multi

	fs.Var(&labels, "l", "label (repeatable or comma-separated)")
	fs.Var(&blockedBy, "blocked-by", "id this issue waits on (repeatable)")
	fs.Var(&discoveredFrom, "discovered-from", "id of the issue this one was discovered from (repeatable)")
	fs.Var(&related, "related", "id of a related issue (repeatable)")

	pos, err := parse(fs, args)
	if err == nil {
		err = need(pos, `tk create "title"`)
	}

	if err != nil {
		return err
	}

	in := store.NewIssue{
		Project: a.proj.Key, Repo: a.proj.Repo, Title: strings.Join(pos, " "), Description: *desc,
		Acceptance: *acc, EstBasis: *basis, Labels: labels,
	}

	if in.Type, err = store.ParseType(*typ); err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	if in.Priority, err = parsePriority(*prio); err != nil {
		return err
	}

	if in.EstActiveMin, err = optMinutes(*active); err != nil {
		return err
	}

	if in.EstWaitMin, err = optMinutes(*wait); err != nil {
		return err
	}

	if in.Due, err = plan.ParseDue(*due, a.now()); err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	if err := a.resolveRelations(ctx, &in, *parent, blockedBy); err != nil {
		return err
	}

	deps, err := a.depEdits(ctx, nil, discoveredFrom, related)
	if err == nil && *start {
		err = a.guardNewWork(ctx, "")
	}

	if err != nil {
		return err
	}

	issue, err := a.createIssue(ctx, in, *from, *until)
	if err == nil {
		issue, err = a.finishCreate(ctx, issue, deps, *start)
	}

	if err != nil {
		return err
	}

	return a.printCreated(&issue, *asJSON, *quiet)
}

func (a *app) startFlags(fs *flag.FlagSet) *bool {
	fs.StringVar(&a.newWork, "new", "", "with --start: "+newUsage)

	return fs.Bool("start", false, "start it right away (tk start)")
}

func (a *app) finishCreate(ctx context.Context, issue store.Issue, deps []depEdit, start bool) (store.Issue, error) {
	if err := a.addDeps(ctx, issue.ID, deps); err != nil {
		return issue, err
	}

	if !start {
		return issue, nil
	}

	if err := a.claimCheckout(ctx); err != nil {
		return issue, err
	}

	return a.st.SetStatus(ctx, a.actor, issue.ID, a.startTransition()) //nolint:wrapcheck // store errors carry context
}

func (a *app) startTransition() store.Transition {
	return store.Transition{
		Status: store.StatusInProgress, Assignee: a.actor,
		Worktree: a.proj.Worktree, Branch: a.proj.Branch, Reason: a.newWork,
	}
}

func (a *app) printCreated(issue *store.Issue, asJSON, quiet bool) error {
	switch {
	case asJSON:
		return a.json(issue)
	case quiet:
		a.printf("%s\n", issue.ID)
	default:
		a.printf("created %s\n", a.line(issue))

		if !issue.Estimated() && issue.Type != store.TypeMilestone && issue.Type != store.TypeFollowup {
			a.printf("  no estimate yet: tk show %s --similar, then tk update %s --active <m> --basis \"...\"\n",
				issue.ID, issue.ID)
		}
	}

	return nil
}

func (a *app) createIssue(ctx context.Context, in store.NewIssue, from, until string) (store.Issue, error) {
	if in.Type != store.TypeFollowup {
		if from != "" || until != "" {
			return store.Issue{}, fmt.Errorf("%w: --from and --until apply to -t followup", ErrUsage)
		}

		return a.st.CreateIssue(ctx, a.actor, in) //nolint:wrapcheck // store errors carry context
	}

	var (
		origin, url string
		t           *plan.Trigger
	)

	if strings.HasPrefix(from, "https://") {
		url = from
	} else if from != "" {
		id, err := a.resolve(ctx, from)
		if err != nil {
			return store.Issue{}, err
		}

		origin = id
	}

	if until != "" {
		trig, err := a.readTrigger(ctx, until)
		if err != nil {
			return store.Issue{}, err
		}

		t = &trig
	}

	return a.createFollowup(ctx, in, origin, url, t)
}

// resolveRelations fills in.Parent and in.BlockedBy from user-supplied refs.
func (a *app) resolveRelations(ctx context.Context, in *store.NewIssue, parent string, blockedBy []string) error {
	if parent != "" {
		id, err := a.resolve(ctx, parent)
		if err != nil {
			return err
		}

		in.Parent = id
	}

	ids, err := a.resolveAll(ctx, blockedBy)
	in.BlockedBy = ids

	return err
}

func (a *app) resolveAll(ctx context.Context, refs []string) ([]string, error) {
	ids := make([]string, 0, len(refs))

	for _, r := range refs {
		id, err := a.resolve(ctx, r)
		if err != nil {
			return nil, err
		}

		ids = append(ids, id)
	}

	return ids, nil
}

// parsedPatch sets the patch fields that need parsing, for the flags given.
func (a *app) parsedPatch(p *store.Patch, set map[string]bool, prio, typ, due string) error {
	if set["p"] || set["priority"] {
		n, err := parsePriority(prio)
		if err != nil {
			return err
		}

		p.Priority = &n
	}

	if set["due"] {
		d, err := plan.ParseDue(due, a.now())
		if err != nil {
			return err //nolint:wrapcheck // already wrapped
		}

		p.Due = &d
	}

	if set["t"] {
		t, err := store.ParseType(typ)
		if err != nil {
			return err //nolint:wrapcheck // already wrapped
		}

		p.Type = &t
	}

	return nil
}

func (a *app) printIssueLine(ctx context.Context, verb, id string) error {
	issue, err := a.st.GetIssue(ctx, id)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	a.printf("%s %s\n", verb, a.line(&issue))

	return nil
}

// transition is the shared body of start, wait, defer, open, close, reopen.
func (a *app) transition(ctx context.Context, name, usage string, args []string,
	build func(fs *flagSet) func() (store.Transition, error),
) error {
	fs := a.flags(name, usage)
	mk := build(&flagSet{fs})

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, "tk "+name+" "+usage); err != nil {
		return err
	}

	t, err := mk()
	if err != nil {
		return err
	}

	for _, ref := range pos {
		if err := a.transitionOne(ctx, ref, t); err != nil {
			return err
		}
	}

	return nil
}

func (a *app) transitionOne(ctx context.Context, ref string, t store.Transition) error {
	id, err := a.claimTarget(ctx, ref, t.Status)
	if err != nil {
		return err
	}

	issue, err := a.st.SetStatus(ctx, a.actor, id, t)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	a.printf("%s %s\n", t.Status, a.line(&issue))

	if t.Status == store.StatusInProgress && issue.Handoff != nil {
		a.printf("%s", handoffText(issue.Handoff, issue.Links, a.now()))
	}

	if t.Status == store.StatusClosed {
		a.afterClose(ctx, &issue)
	}

	if t.Status == store.StatusWaiting {
		a.warnUnlinked(ctx, &issue)
		a.suggestNext(ctx, "while it waits")
	}

	return nil
}

// claimTarget resolves ref, and for a claim also checks that the checkout and the open PRs allow it.
func (a *app) claimTarget(ctx context.Context, ref string, to store.Status) (string, error) {
	if to != store.StatusInProgress {
		return a.resolve(ctx, ref)
	}

	if err := a.claimCheckout(ctx); err != nil {
		return "", err
	}

	if id, err := a.claimPR(ctx, ref); id != "" || (err != nil && !errors.Is(err, store.ErrNotFound)) {
		return id, err
	}

	id, err := a.resolve(ctx, ref)
	if err != nil {
		return "", err
	}

	return id, a.guardNewWork(ctx, id)
}

// warnUnlinked says why a waiting issue will not close on its own: only a PR link
// lets tk see the merge.
func (a *app) warnUnlinked(ctx context.Context, issue *store.Issue) {
	if issue.WaitOn != "ci" && issue.WaitOn != "review" {
		return
	}

	full, err := a.st.GetIssue(ctx, issue.ID)
	if err != nil || slices.ContainsFunc(full.Links, func(l store.Link) bool { return l.Kind == "pr" }) {
		return
	}

	a.warnf("%s has no PR link, so it will not close when the PR merges: tk update %s --link <pr url>",
		issue.ID, issue.ID)
}

func (a *app) afterClose(ctx context.Context, issue *store.Issue) {
	act, wait := issue.Elapsed(a.now())
	if issue.EstActiveMin != nil {
		a.printf("  actual %s active vs estimate %s", plan.FormatMinutes(plan.Minutes(act)),
			plan.FormatMinutes(*issue.EstActiveMin))

		if issue.EstWaitMin != nil || wait > 0 {
			est := 0
			if issue.EstWaitMin != nil {
				est = *issue.EstWaitMin
			}

			a.printf("; %s wait vs %s", plan.FormatMinutes(plan.Minutes(wait)), plan.FormatMinutes(est))
		}

		a.printf("\n")
	}

	a.snapshot(ctx, "close")
	a.suggestNext(ctx, "next")
}

func (a *app) suggestNext(ctx context.Context, why string) {
	if b := a.board(ctx, prMaxAge); b != nil && len(b.Move) > 0 {
		a.printf("  %s: %s (tk next)\n", why, nextText(&b.Move[0]))

		return
	}

	g, err := a.graph(ctx, false)
	if err != nil {
		return
	}

	ready := g.Ready()
	if len(ready) == 0 {
		return
	}

	a.printf("  ready %s: %s\n", why, a.line(&ready[0]))
}

// flagSet narrows *flag.FlagSet for transition builders.
type flagSet struct{ *flag.FlagSet }

func cmdStart(ctx context.Context, a *app, args []string) error {
	const synopsis = "<id|repo#N>... [--new why] [--force]"

	return a.transition(ctx, "start", synopsis, args, func(fs *flagSet) func() (store.Transition, error) {
		force := fs.Bool("force", false, "claim even when another session holds this checkout or a person reserved it")
		fs.StringVar(&a.newWork, "new", "", newUsage)

		return func() (store.Transition, error) {
			a.force = *force

			return a.startTransition(), nil
		}
	})
}

func cmdWait(ctx context.Context, a *app, args []string) error {
	return a.transition(ctx, "wait", "<id>... --on review|ci|human|resource|external", args,
		func(fs *flagSet) func() (store.Transition, error) {
			on := fs.String("on", "review", "what it waits on: "+strings.Join(store.WaitReasons, ", "))
			note := fs.String("note", "", "free-form note")

			return func() (store.Transition, error) {
				return store.Transition{Status: store.StatusWaiting, WaitOn: *on, Reason: *note}, nil
			}
		})
}

func cmdClose(ctx context.Context, a *app, args []string) error {
	return a.transition(ctx, "close", "<id>... --reason \"...\"", args,
		func(fs *flagSet) func() (store.Transition, error) {
			reason := fs.String("reason", "done", "close reason")

			return func() (store.Transition, error) {
				return store.Transition{Status: store.StatusClosed, Reason: *reason}, nil
			}
		})
}

func guessLinkKind(url string) string {
	switch {
	case strings.Contains(url, "/pull/") || strings.Contains(url, "/merge_requests/"):
		return "pr"
	case strings.Contains(url, "/actions/runs/") || strings.Contains(url, "/pipelines/"):
		return "ci"
	case strings.Contains(url, "/commit/"):
		return "commit"
	case strings.Contains(url, "claude.ai/") || strings.Contains(url, "/artifact"):
		return "artifact"
	default:
		return "doc"
	}
}
