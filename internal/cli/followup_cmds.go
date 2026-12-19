package cli

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

const untilUsage = "what reopens it: a day (YYYY-MM-DD, fri), a delay (3d), a PR or issue " +
	"(URL, owner/repo#N, or repo#N in this project's repositories, on merge or close), or a tk issue id (on close)"

var shortRefRE = regexp.MustCompile(`^([\w.-]+)#(\d+)$`)

// fullRef names repo#N's owner from this project's repositories, and leaves anything else as typed.
func (a *app) fullRef(ctx context.Context, v string) (string, error) {
	m := shortRefRE.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return v, nil
	}

	var owners []string

	for _, r := range a.prRepos(ctx) {
		if strings.EqualFold(path.Base(r), m[1]) {
			owners = append(owners, r)
		}
	}

	switch len(owners) {
	case 0:
		return "", fmt.Errorf("%w: no repository named %s in this project; write owner/%s#%s", ErrUsage,
			m[1], m[1], m[2])
	case 1:
		return owners[0] + "#" + m[2], nil
	default:
		return "", fmt.Errorf("%w: %s is %s; write one of them", ErrUsage, m[1], strings.Join(owners, " or "))
	}
}

func (a *app) readTrigger(ctx context.Context, v string) (plan.Trigger, error) {
	v, err := a.fullRef(ctx, v)
	if err != nil {
		return plan.Trigger{}, err
	}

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

	if err := need(pos, `tk handoff <id> --state "..." --next "..."`); err != nil {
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
