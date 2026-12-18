package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/kyleking/taime-keeper/internal/store"
)

type updateFlags struct {
	set                                         map[string]bool
	title, desc, acceptance, notes, appendNotes string
	prio, typ, parent, assignee, due            string
	active, wait, basis                         string
	comment, linkKind, linkTitle                string
	status, until, note                         string
	labels, unlabels, rmDeps                    multi
	blockedBy, related, discoveredFrom          multi
	links, unlinks                              repeated
}

func (u *updateFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&u.title, "title", "", "new title")
	fs.StringVar(&u.desc, "d", "", "new description")
	fs.StringVar(&u.acceptance, "acceptance", "", "new acceptance criteria")
	fs.StringVar(&u.notes, "notes", "", "replace notes")
	fs.StringVar(&u.appendNotes, "append-notes", "", "append a line to notes")
	fs.StringVar(&u.prio, "p", "", "priority 0-4")
	fs.StringVar(&u.prio, "priority", "", "same as -p")
	fs.StringVar(&u.typ, "t", "", "type (promote a followup with -t goal)")
	fs.StringVar(&u.parent, "parent", "", "move under this parent")
	fs.StringVar(&u.assignee, "assignee", "", "assignee")
	fs.StringVar(&u.due, "due", "", dueUsage+", or none to clear")
	fs.StringVar(&u.active, "active", "", "estimated active (agent/machine) time: work the agent or its tools do")
	fs.StringVar(&u.wait, "wait", "", "estimated wait time: review, CI queue, human answers, free CPU slot")
	fs.StringVar(&u.basis, "basis", "", "why the estimate: which similar issues, and why faster or slower")
	fs.StringVar(&u.comment, "comment", "", "add a comment")
	fs.StringVar(&u.linkKind, "link-kind", "", "kind of the --link URLs: pr, ci, artifact, commit, doc, or guessed")
	fs.StringVar(&u.linkTitle, "link-title", "", "title of the --link URLs")
	fs.StringVar(&u.status, "status", "", "deferred (set aside) or open (return from waiting, deferred, or closed)")
	fs.StringVar(&u.until, "until", "", "with --status deferred, "+untilUsage+"; empty waits for --status open")
	fs.StringVar(&u.note, "note", "", "why, recorded with the status change")
	fs.StringVar(&u.note, "reason", "", "same as --note")
	fs.Var(&u.labels, "label", "add a label (repeatable or comma-separated)")
	fs.Var(&u.unlabels, "unlabel", "remove a label (repeatable or comma-separated)")
	fs.Var(&u.blockedBy, "blocked-by", "add: this issue waits on that id (repeatable)")
	fs.Var(&u.related, "related", "add a related issue (repeatable)")
	fs.Var(&u.discoveredFrom, "discovered-from", "add the issue this one was discovered from (repeatable)")
	fs.Var(&u.rmDeps, "rm-dep", "remove every dependency on this id (repeatable)")
	fs.Var(&u.links, "link", "attach a PR, CI run, artifact, commit, or doc URL (repeatable)")
	fs.Var(&u.unlinks, "unlink", "detach an attached URL, exactly as shown by tk show (repeatable)")
}

type estimateEdit struct {
	active, wait *int
	basis        string
}

type depEdit struct {
	to  string
	typ store.DepType
}

type updatePlan struct {
	patch      store.Patch
	transition *store.Transition
	estimate   *estimateEdit
	comment    string
	parent     string
	labels     []string
	unlabels   []string
	rmDeps     []string
	links      []store.Link
	unlinks    []string
	deps       []depEdit
}

func (p *updatePlan) empty() bool {
	return p.patch == (store.Patch{}) && p.estimate == nil && p.transition == nil && p.parent == "" &&
		p.comment == "" && len(p.labels)+len(p.unlabels)+len(p.deps)+len(p.rmDeps)+len(p.links)+len(p.unlinks) == 0
}

func cmdUpdate(ctx context.Context, a *app, args []string) error {
	fs := a.flags("update", "<id> [flags]")

	var u updateFlags

	u.bind(fs)

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, "tk update <id> [flags]"); err != nil {
		return err
	}

	id, err := a.resolve(ctx, pos[0])
	if err != nil {
		return err
	}

	u.set = map[string]bool{}
	fs.Visit(func(f *flag.Flag) { u.set[f.Name] = true })

	up, err := a.planUpdate(ctx, &u)
	if err != nil {
		return err
	}

	if up.empty() {
		return fmt.Errorf("%w: nothing to update (see tk update -h)", ErrUsage)
	}

	if err := a.applyUpdate(ctx, id, up); err != nil {
		return err
	}

	if up.transition != nil {
		return a.transitionOne(ctx, id, *up.transition)
	}

	return a.printIssueLine(ctx, "updated", id)
}

func (a *app) planUpdate(ctx context.Context, u *updateFlags) (*updatePlan, error) {
	up := &updatePlan{labels: u.labels, unlabels: u.unlabels, comment: u.comment}

	strFlag := func(name string, v *string) *string {
		if u.set[name] {
			return v
		}

		return nil
	}
	up.patch.Title, up.patch.Description, up.patch.Acceptance = strFlag("title", &u.title), strFlag("d", &u.desc),
		strFlag("acceptance", &u.acceptance)
	up.patch.Notes, up.patch.AppendNotes, up.patch.Assignee = strFlag("notes", &u.notes),
		strFlag("append-notes", &u.appendNotes), strFlag("assignee", &u.assignee)

	if err := a.parsedPatch(&up.patch, u.set, u.prio, u.typ, u.due); err != nil {
		return nil, err
	}

	steps := []func(context.Context, *updateFlags, *updatePlan) error{
		a.planRelations, a.planLinks, a.planEstimate, a.planTransition,
	}
	for _, step := range steps {
		if err := step(ctx, u, up); err != nil {
			return nil, err
		}
	}

	return up, nil
}

func (a *app) planRelations(ctx context.Context, u *updateFlags, up *updatePlan) error {
	var err error

	if u.set["parent"] {
		if up.parent, err = a.resolve(ctx, u.parent); err != nil {
			return err
		}
	}

	if up.deps, err = a.depEdits(ctx, u.blockedBy, u.discoveredFrom, u.related); err != nil {
		return err
	}

	up.rmDeps, err = a.resolveAll(ctx, u.rmDeps)

	return err
}

// depEdits resolves the refs of each kind into the dependencies they add.
func (a *app) depEdits(ctx context.Context, blockedBy, discoveredFrom, related multi) ([]depEdit, error) {
	var edits []depEdit

	for _, e := range []struct {
		typ  store.DepType
		refs multi
	}{
		{store.DepBlocks, blockedBy}, {store.DepDiscoveredFrom, discoveredFrom}, {store.DepRelated, related},
	} {
		ids, err := a.resolveAll(ctx, e.refs)
		if err != nil {
			return nil, err
		}

		for _, id := range ids {
			edits = append(edits, depEdit{to: id, typ: e.typ})
		}
	}

	return edits, nil
}

func (*app) planLinks(_ context.Context, u *updateFlags, up *updatePlan) error {
	up.unlinks = u.unlinks

	if len(u.links) == 0 {
		if u.linkKind != "" || u.linkTitle != "" {
			return fmt.Errorf("%w: --link-kind and --link-title need --link", ErrUsage)
		}

		return nil
	}

	for _, url := range u.links {
		kind := u.linkKind
		if kind == "" {
			kind = guessLinkKind(url)
		}

		l := store.Link{Kind: kind, URL: url, Title: u.linkTitle}
		if err := store.ValidateLink(l); err != nil {
			return err //nolint:wrapcheck // already wrapped
		}

		up.links = append(up.links, l)
	}

	return nil
}

func (*app) planEstimate(_ context.Context, u *updateFlags, up *updatePlan) error {
	if u.active == "" && u.wait == "" {
		if u.basis != "" {
			return fmt.Errorf("%w: --basis goes with --active and/or --wait", ErrUsage)
		}

		return nil
	}

	act, err := optMinutes(u.active)
	if err != nil {
		return err
	}

	wt, err := optMinutes(u.wait)
	if err != nil {
		return err
	}

	up.estimate = &estimateEdit{active: act, wait: wt, basis: u.basis}

	return nil
}

func (a *app) planTransition(ctx context.Context, u *updateFlags, up *updatePlan) error {
	if u.status == "" && u.until != "" {
		u.status = string(store.StatusDeferred)

		a.warnf("--until given without --status: deferring this issue (--status deferred --until %s)", u.until)
	}

	if u.status == "" {
		if u.note != "" {
			return fmt.Errorf("%w: --note needs --status, e.g. --status deferred --note %q", ErrUsage, u.note)
		}

		return nil
	}

	st, err := store.ParseStatus(u.status)
	if err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	t := store.Transition{Status: st, Reason: u.note}

	switch st {
	case store.StatusDeferred:
		if u.until != "" {
			trig, err := a.readTrigger(ctx, u.until)
			if err != nil {
				return err
			}

			t.Until = trig.Stored()
		}
	case store.StatusOpen:
		if u.until != "" {
			return fmt.Errorf("%w: --until applies to --status deferred", ErrUsage)
		}
	default:
		return fmt.Errorf("%w: --status takes deferred or open (use tk start, tk wait, or tk close)", ErrUsage)
	}

	up.transition = &t

	return nil
}

func (a *app) applyUpdate(ctx context.Context, id string, up *updatePlan) error {
	if up.patch != (store.Patch{}) {
		if err := a.st.UpdateIssue(ctx, a.actor, id, up.patch); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}
	}

	if err := a.applyRelations(ctx, id, up); err != nil {
		return err
	}

	if e := up.estimate; e != nil {
		if err := a.st.SetEstimate(ctx, a.actor, id, e.active, e.wait, e.basis); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}

		if e.basis == "" {
			a.warnf("--basis helps calibration; say which issues this is like and why")
		}
	}

	for _, url := range up.unlinks {
		if found, err := a.st.RemoveLink(ctx, a.actor, id, url); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		} else if !found {
			return fmt.Errorf("%w: %s has no link %q", store.ErrNotFound, id, url)
		}
	}

	for k := range up.links {
		if _, err := a.st.AddLink(ctx, a.actor, id, up.links[k]); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}
	}

	if up.comment == "" {
		return nil
	}

	return a.st.AddComment(ctx, a.actor, id, up.comment) //nolint:wrapcheck // store errors carry context
}

func (a *app) addDeps(ctx context.Context, id string, deps []depEdit) error {
	for _, d := range deps {
		if err := a.st.AddDep(ctx, a.actor, id, d.to, d.typ); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}
	}

	return nil
}

func (a *app) applyRelations(ctx context.Context, id string, up *updatePlan) error {
	if up.parent != "" {
		if err := a.st.AddDep(ctx, a.actor, id, up.parent, store.DepParentChild); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}
	}

	if err := a.addDeps(ctx, id, up.deps); err != nil {
		return err
	}

	for _, to := range up.rmDeps {
		if err := a.st.RemoveDep(ctx, a.actor, id, to); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}
	}

	for _, l := range up.labels {
		if err := a.st.AddLabel(ctx, a.actor, id, l); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}
	}

	for _, l := range up.unlabels {
		if err := a.st.RemoveLabel(ctx, a.actor, id, l); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}
	}

	return nil
}
