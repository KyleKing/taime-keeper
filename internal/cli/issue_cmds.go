package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

// Positional argument counts for commands that take more than one.
const (
	depArgs     = 3 // add|rm, issue, depends-on
	labelArgs   = 3 // add|rm, issue, first label
	linkArgs    = 2 // id, url
	commentArgs = 2 // id, text
	answerArgs  = 2 // question number, answer
)

const dueUsage = "the day it should be done by: YYYY-MM-DD or a weekday (fri is the next Friday, today included)"

func cmdCreate(ctx context.Context, a *app, args []string) error {
	fs := a.flags("create", `"title" [flags]`)
	typ := fs.String("t", "goal", "type: milestone, goal, checkpoint, bug, chore")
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

	var labels, blockedBy multi

	fs.Var(&labels, "l", "label (repeatable or comma-separated)")
	fs.Var(&blockedBy, "blocked-by", "id this issue waits on (repeatable)")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, 1, `tk create "title"`); err != nil {
		return err
	}

	in := store.NewIssue{
		Project: a.proj.Key, Title: strings.Join(pos, " "), Description: *desc, Acceptance: *acc,
		EstBasis: *basis, Labels: labels,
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

	issue, err := a.st.CreateIssue(ctx, a.actor, in)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	switch {
	case *asJSON:
		return a.json(issue)
	case *quiet:
		a.printf("%s\n", issue.ID)
	default:
		a.printf("created %s\n", a.line(&issue))

		if !issue.Estimated() && issue.Type != store.TypeMilestone {
			a.printf("  no estimate yet: tk similar %s, then tk estimate %s --active <m> --basis \"...\"\n",
				issue.ID, issue.ID)
		}
	}

	return nil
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

	for _, b := range blockedBy {
		id, err := a.resolve(ctx, b)
		if err != nil {
			return err
		}

		in.BlockedBy = append(in.BlockedBy, id)
	}

	return nil
}

func cmdUpdate(ctx context.Context, a *app, args []string) error {
	fs := a.flags("update", "<id> [flags]")
	title := fs.String("title", "", "new title")
	desc := fs.String("d", "", "new description")
	acc := fs.String("acceptance", "", "new acceptance criteria")
	notes := fs.String("notes", "", "replace notes")
	appendNotes := fs.String("append-notes", "", "append a line to notes")
	prio := fs.String("p", "", "priority 0-4")
	fs.StringVar(prio, "priority", "", "same as -p")
	typ := fs.String("t", "", "type")
	parent := fs.String("parent", "", "move under this parent")
	assignee := fs.String("assignee", "", "assignee")
	due := fs.String("due", "", dueUsage+", or none to clear")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, 1, "tk update <id> [flags]"); err != nil {
		return err
	}

	id, err := a.resolve(ctx, pos[0])
	if err != nil {
		return err
	}

	var p store.Patch

	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	strFlag := func(name string, v *string) *string {
		if set[name] {
			return v
		}

		return nil
	}
	p.Title, p.Description, p.Acceptance = strFlag("title", title), strFlag("d", desc), strFlag("acceptance", acc)
	p.Notes, p.AppendNotes, p.Assignee = strFlag("notes", notes), strFlag("append-notes", appendNotes),
		strFlag("assignee", assignee)

	if err := a.parsedPatch(&p, set, *prio, *typ, *due); err != nil {
		return err
	}

	if err := a.st.UpdateIssue(ctx, a.actor, id, p); err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if set["parent"] {
		pid, err := a.resolve(ctx, *parent)
		if err != nil {
			return err
		}

		if err := a.st.AddDep(ctx, a.actor, id, pid, store.DepParentChild); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}
	}

	return a.printIssueLine(ctx, "updated", id)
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

	if err := need(pos, 1, "tk "+name+" "+usage); err != nil {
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
	id, err := a.resolve(ctx, ref)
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
		a.suggestNext(ctx, "while it waits")
	}

	return nil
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
	return a.transition(ctx, "start", "<id>...", args, func(*flagSet) func() (store.Transition, error) {
		return func() (store.Transition, error) {
			return store.Transition{
				Status: store.StatusInProgress, Assignee: a.actor,
				Worktree: a.proj.Worktree, Branch: a.proj.Branch,
			}, nil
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

func cmdDefer(ctx context.Context, a *app, args []string) error {
	return a.transition(ctx, "defer", `<id>... [--until <when>] [--note "why"]`, args,
		func(fs *flagSet) func() (store.Transition, error) {
			note := fs.String("note", "", "why")
			until := fs.String("until", "", untilUsage+"; empty waits for tk open")

			return func() (store.Transition, error) {
				t := store.Transition{Status: store.StatusDeferred, Reason: *note}
				if *until == "" {
					return t, nil
				}

				trig, err := a.readTrigger(ctx, *until)
				t.Until = trig.Stored()

				return t, err
			}
		})
}

func cmdOpen(ctx context.Context, a *app, args []string) error {
	return a.transition(ctx, "open", "<id>...", args, func(fs *flagSet) func() (store.Transition, error) {
		note := fs.String("note", "", "why")

		return func() (store.Transition, error) {
			return store.Transition{Status: store.StatusOpen, Reason: *note}, nil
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

func cmdReopen(ctx context.Context, a *app, args []string) error {
	return a.transition(ctx, "reopen", "<id>...", args, func(fs *flagSet) func() (store.Transition, error) {
		note := fs.String("note", "", "why")

		return func() (store.Transition, error) {
			return store.Transition{Status: store.StatusOpen, Reason: *note}, nil
		}
	})
}

func cmdEstimate(ctx context.Context, a *app, args []string) error {
	fs := a.flags("estimate", "<id> --active 45m [--wait 2h] --basis \"...\"")
	active := fs.String("active", "", "active (agent/machine) time: work the agent or its tools do")
	wait := fs.String("wait", "", "wait time: review, CI queue, human answers, free CPU slot")
	basis := fs.String("basis", "", "reasoning: which similar issues, and why faster or slower")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, 1, "tk estimate <id> --active 45m --basis \"...\""); err != nil {
		return err
	}

	if *active == "" && *wait == "" {
		return fmt.Errorf("%w: give --active and/or --wait", ErrUsage)
	}

	id, err := a.resolve(ctx, pos[0])
	if err != nil {
		return err
	}

	act, err := optMinutes(*active)
	if err != nil {
		return err
	}

	wt, err := optMinutes(*wait)
	if err != nil {
		return err
	}

	if err := a.st.SetEstimate(ctx, a.actor, id, act, wt, *basis); err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if *basis == "" {
		fmt.Fprintln(a.env.Stderr, "note: --basis helps calibration; say which issues this is like and why") //nolint:errcheck,lll // best effort
	}

	return a.printIssueLine(ctx, "estimated", id)
}

func cmdDep(ctx context.Context, a *app, args []string) error {
	fs := a.flags("dep", "add|rm <issue> <depends-on> [--type blocks]")
	typ := fs.String("type", "blocks", "blocks, parent-child, related, discovered-from")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, depArgs, "tk dep add|rm <issue> <depends-on>"); err != nil {
		return err
	}

	from, err := a.resolve(ctx, pos[1])
	if err != nil {
		return err
	}

	to, err := a.resolve(ctx, pos[2])
	if err != nil {
		return err
	}

	switch pos[0] {
	case "add":
		dt, err := store.ParseDepType(*typ)
		if err != nil {
			return err //nolint:wrapcheck // already wrapped
		}

		if err := a.st.AddDep(ctx, a.actor, from, to, dt); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}

		a.printf("%s %s %s\n", from, dt, to)
	case "rm", "remove":
		if err := a.st.RemoveDep(ctx, a.actor, from, to); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}

		a.printf("removed %s -> %s\n", from, to)
	default:
		return fmt.Errorf("%w: tk dep add|rm", ErrUsage)
	}

	return nil
}

func cmdLabel(ctx context.Context, a *app, args []string) error {
	fs := a.flags("label", "add|rm <issue> <label>...")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, labelArgs, "tk label add|rm <issue> <label>..."); err != nil {
		return err
	}

	id, err := a.resolve(ctx, pos[1])
	if err != nil {
		return err
	}

	for _, l := range pos[2:] {
		switch pos[0] {
		case "add":
			err = a.st.AddLabel(ctx, a.actor, id, l)
		case "rm", "remove":
			err = a.st.RemoveLabel(ctx, a.actor, id, l)
		default:
			return fmt.Errorf("%w: tk label add|rm", ErrUsage)
		}

		if err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}
	}

	return a.printIssueLine(ctx, "labeled", id)
}

func cmdLink(ctx context.Context, a *app, args []string) error {
	fs := a.flags("link", "<id> <url> [--kind pr|ci|artifact|commit|doc] [--title ...]")
	kind := fs.String("kind", "", "pr, ci, artifact, commit, doc (guessed from the URL when empty)")
	title := fs.String("title", "", "title")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, linkArgs, "tk link <id> <url>"); err != nil {
		return err
	}

	id, err := a.resolve(ctx, pos[0])
	if err != nil {
		return err
	}

	k := *kind
	if k == "" {
		k = guessLinkKind(pos[1])
	}

	if _, err := a.st.AddLink(ctx, a.actor, id, store.Link{Kind: k, URL: pos[1], Title: *title}); err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	a.printf("linked %s %s %s\n", id, k, pos[1])

	return nil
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

func cmdComment(ctx context.Context, a *app, args []string) error {
	fs := a.flags("comment", `<id> "text"`)

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, commentArgs, `tk comment <id> "text"`); err != nil {
		return err
	}

	id, err := a.resolve(ctx, pos[0])
	if err != nil {
		return err
	}

	if err := a.st.AddComment(ctx, a.actor, id, strings.Join(pos[1:], " ")); err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	a.printf("commented on %s\n", id)

	return nil
}
