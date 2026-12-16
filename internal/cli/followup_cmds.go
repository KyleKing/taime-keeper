package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

const untilUsage = "what reopens it: a day (YYYY-MM-DD, fri), a delay (3d), a PR or issue " +
	"(URL or owner/repo#N, on merge or close), or a tk issue id (on close)"

func (a *app) readTrigger(ctx context.Context, v string) (plan.Trigger, error) {
	t, err := plan.ReadTrigger(v, a.now(), func(ref string) (string, error) { return a.resolve(ctx, ref) })
	if err != nil {
		return plan.Trigger{}, fmt.Errorf("%w: --until: %w", ErrUsage, err)
	}

	return t, nil
}

// repeated is a repeatable string flag that keeps commas, for prose.
type repeated []string

func (r *repeated) String() string { return strings.Join(*r, "; ") }

func (r *repeated) Set(v string) error {
	if v = strings.TrimSpace(v); v != "" {
		*r = append(*r, v)
	}

	return nil
}

func cmdFollowup(ctx context.Context, a *app, args []string) error {
	fs := a.flags("followup", `[<id>|<url>] "text" [--until <when>]   (no arguments: list follow-ups)

A follow-up is a reminder tied to an issue or URL that carries no estimate and
stays out of the forecast. With --until it is deferred and returns to tk ready
and tk status when the trigger fires; without, it is due now. Triggers on a PR
or GitHub issue are checked by tk status and session start.

Promote one to real work with tk update <id> -t goal (then tk estimate), or
drop it with tk close <id> --reason "dropped: ...".`)
	until := fs.String("until", "", untilUsage)
	prio := fs.String("p", "2", "priority 0-4 (0 highest)")
	asJSON := fs.Bool("json", false, "JSON output")
	quiet := fs.Bool("q", false, "print only the id")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if len(pos) == 0 {
		return a.listFollowups(ctx, *asJSON)
	}

	in := store.NewIssue{Project: a.proj.Key, Type: store.TypeFollowup}
	if in.Priority, err = parsePriority(*prio); err != nil {
		return err
	}

	var from, url string

	if len(pos) > 1 {
		if strings.HasPrefix(pos[0], "https://") {
			url, pos = pos[0], pos[1:]
		} else if id, err := a.resolve(ctx, pos[0]); err == nil {
			from, pos = id, pos[1:]
		}
	}

	in.Title = strings.Join(pos, " ")

	var t *plan.Trigger

	if *until != "" {
		trig, err := a.readTrigger(ctx, *until)
		if err != nil {
			return err
		}

		t = &trig
	}

	issue, err := a.createFollowup(ctx, in, from, url, t)
	if err != nil {
		return err
	}

	switch {
	case *asJSON:
		return a.json(issue)
	case *quiet:
		a.printf("%s\n", issue.ID)
	default:
		a.printf("created %s\n", a.line(&issue))
	}

	return nil
}

func (a *app) createFollowup(ctx context.Context, in store.NewIssue, from, url string, t *plan.Trigger,
) (store.Issue, error) {
	issue, err := a.st.CreateIssue(ctx, a.actor, in)
	if err != nil {
		return store.Issue{}, err //nolint:wrapcheck // store errors carry context
	}

	if from != "" {
		if err := a.st.AddDep(ctx, a.actor, issue.ID, from, store.DepDiscoveredFrom); err != nil {
			return store.Issue{}, err //nolint:wrapcheck // store errors carry context
		}
	}

	if url != "" {
		if _, err := a.st.AddLink(ctx, a.actor, issue.ID, store.Link{Kind: guessLinkKind(url), URL: url}); err != nil {
			return store.Issue{}, err //nolint:wrapcheck // store errors carry context
		}
	}

	if t == nil {
		return issue, nil
	}

	//nolint:wrapcheck // store errors carry context
	return a.st.SetStatus(ctx, a.actor, issue.ID, store.Transition{Status: store.StatusDeferred, Until: t.Stored()})
}

func (a *app) listFollowups(ctx context.Context, asJSON bool) error {
	a.reconcile(ctx, false)

	g, err := a.graph(ctx, false)
	if err != nil {
		return err
	}

	due := g.FollowupsDue()

	var pending []plan.Deferral

	deferred := g.Deferred()
	for k := range deferred {
		if deferred[k].Issue.Type == store.TypeFollowup {
			pending = append(pending, deferred[k])
		}
	}

	if asJSON {
		return a.json(map[string]any{"due": nonNil(due), "pending": nonNil(pending)})
	}

	if len(due)+len(pending) == 0 {
		a.printf("no follow-ups\n")

		return nil
	}

	from := func(i *store.Issue) string {
		if f := g.DiscoveredFrom(i.ID); f != "" {
			return "  (from " + f + ")"
		}

		return ""
	}

	for k := range due {
		a.printf("%s%s\n", a.line(&due[k]), from(&due[k]))
	}

	for k := range pending {
		a.printf("%s%s\n", a.line(&pending[k].Issue), from(&pending[k].Issue))
	}

	return nil
}

func cmdHandoff(ctx context.Context, a *app, args []string) error {
	fs := a.flags("handoff", `<id> --state "..." --next "..." [--question "..."]... [--link <url>]...

Leaves a short note for the next session that starts the issue, replacing any
earlier one, and releases your claim. tk start, tk show, and the session start
briefing show it. Keep it to what the next agent cannot rediscover quickly.`)
	state := fs.String("state", "", "where the work stands: what is done, what is half done")
	next := fs.String("next", "", "the next step for whoever picks it up")

	var questions, links repeated

	fs.Var(&questions, "question", "an open question the next agent must settle (repeatable)")
	fs.Var(&links, "link", "a PR, run, or doc URL to attach to the issue (repeatable)")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, 1, `tk handoff <id> --state "..." --next "..."`); err != nil {
		return err
	}

	id, err := a.resolve(ctx, pos[0])
	if err != nil {
		return err
	}

	ls := make([]store.Link, 0, len(links))
	for _, u := range links {
		ls = append(ls, store.Link{Kind: guessLinkKind(u), URL: u})
	}

	issue, err := a.st.SetHandoff(ctx, a.actor, id,
		store.Handoff{State: *state, Next: *next, Questions: questions}, ls)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	a.printf("handed off %s\n", a.line(&issue))

	return nil
}

// handoffText renders a handoff and the links it should be read with.
func handoffText(h *store.Handoff, links []store.Link, now time.Time) string {
	var b strings.Builder

	fmt.Fprintf(&b, "  handoff from %s, %s ago:\n", shortActor(h.By), plan.Ago(now, h.At))

	if h.State != "" {
		fmt.Fprintf(&b, "    state: %s\n", h.State)
	}

	if h.Next != "" {
		fmt.Fprintf(&b, "    next:  %s\n", h.Next)
	}

	for _, q := range h.Questions {
		fmt.Fprintf(&b, "    open:  %s\n", q)
	}

	for _, l := range links {
		fmt.Fprintf(&b, "    %-6s %s\n", l.Kind+":", l.URL)
	}

	return b.String()
}
