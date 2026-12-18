package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/checkout"
	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

// ErrCheckoutTaken is returned when a claim targets a checkout another session holds or a person reserved.
var ErrCheckoutTaken = errors.New("checkout taken")

// root is the directory whose child checkouts tk lists: the parent of the current
// checkout, or the current directory when it is not inside a repository.
func (a *app) root() string {
	if a.rootDir != "" {
		return a.rootDir
	}

	if _, err := os.Stat(filepath.Join(a.proj.Worktree, ".git")); err == nil {
		return filepath.Dir(a.proj.Worktree)
	}

	return a.env.Dir
}

// actorIdle answers why actor looks gone, or "" when it is live.
// The since time stands in for its last activity when tk has seen none.
func (a *app) actorIdle(ctx context.Context, actor string, since time.Time) string {
	now := a.now()
	last, _ := a.st.LastEventAt(ctx, actor) //nolint:errcheck // an unreadable log reads as no activity

	if sess, err := a.st.GetSession(ctx, actor); err == nil {
		if sess.EndedAt != nil {
			return "session ended " + plan.Ago(now, *sess.EndedAt) + " ago"
		}

		last = latest(last, sess.LastSeen)
	}

	if last.IsZero() {
		last = since
	}

	if now.Sub(last) < liveWindow {
		return ""
	}

	return "no activity for " + plan.Ago(now, last)
}

// sessionEnded is whether actor's session finished, so a claim it left behind holds no checkout.
func (a *app) sessionEnded(ctx context.Context, actor string) bool {
	sess, err := a.st.GetSession(ctx, actor)

	return err == nil && sess.EndedAt != nil
}

// checkoutRows joins dirs with every project's claims, live sessions, and reservations.
func (a *app) checkoutRows(ctx context.Context, dirs []checkout.Dir) ([]checkout.Row, error) {
	claims, err := a.st.ListIssues(ctx, store.Filter{
		Statuses: []store.Status{store.StatusInProgress, store.StatusWaiting},
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	claims = slices.DeleteFunc(claims, func(i store.Issue) bool { return a.sessionEnded(ctx, i.Assignee) })

	sessions, err := a.st.Sessions(ctx, "", a.now().Add(-liveWindow))
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	reserved, err := a.st.Reservations(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	since := map[string]time.Time{}
	for k := range claims {
		since[claims[k].Assignee] = claims[k].StateSince
	}

	idle := map[string]string{}

	return checkout.Join(dirs, claims, sessions, reserved, a.now(), func(actor string) string {
		if why, ok := idle[actor]; ok {
			return why
		}

		idle[actor] = a.actorIdle(ctx, actor, since[actor])

		return idle[actor]
	}), nil
}

// currentCheckout answers the row for the checkout this command runs in. Reservations outside the
// requested dirs add rows of their own, so the row is found by path, never by position.
func (a *app) currentCheckout(ctx context.Context) (*checkout.Row, error) {
	path := a.proj.Worktree
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}

	rows, err := a.checkoutRows(ctx, []checkout.Dir{{Path: path}})
	if err != nil {
		return nil, err
	}

	for k := range rows {
		if rows[k].Path == path {
			return &rows[k], nil
		}
	}

	return nil, fmt.Errorf("%w: no row for %s", store.ErrNotFound, path)
}

// claimCheckout refuses a claim in a checkout another live session holds or a person reserved.
func (a *app) claimCheckout(ctx context.Context) error {
	if a.force {
		return nil
	}

	row, err := a.currentCheckout(ctx)
	if err != nil {
		return err
	}

	if why := checkout.Conflict(row, a.actor); why != "" {
		return fmt.Errorf("%w: %s is %s; pick a free one from tk checkouts, or --force",
			ErrCheckoutTaken, filepath.Base(a.proj.Worktree), why)
	}

	return nil
}

// heldCheckouts answers the held or reserved checkouts beside this one, without asking git.
func (a *app) heldCheckouts(ctx context.Context) []checkout.Row {
	dirs, err := checkout.List(a.root())
	if err != nil {
		return nil
	}

	rows, err := a.checkoutRows(ctx, dirs)
	if err != nil {
		return nil
	}

	var out []checkout.Row

	for k := range rows {
		if rows[k].Reserved != nil || len(rows[k].Holders) > 0 {
			out = append(out, rows[k])
		}
	}

	return out
}

// checkoutWarning tells a session starting in a checkout it should not use who does.
func (a *app) checkoutWarning(ctx context.Context) string {
	row, err := a.currentCheckout(ctx)
	if err != nil {
		return ""
	}

	why := checkout.Conflict(row, a.actor)
	if why == "" {
		return ""
	}

	return fmt.Sprintf("WARNING: this checkout (%s) is %s. Stop and tell the user before editing here; "+
		"`tk checkouts` lists free ones.\n\n", filepath.Base(a.proj.Worktree), why)
}

func cmdCheckouts(ctx context.Context, a *app, args []string) error {
	fs := a.flags("checkouts",
		"[--root DIR] [--reserve|--unreserve DIR... [--for PERSON] [--why TEXT] [--until DAY]] [--json]")
	root := fs.String("root", "", "directory holding the checkouts (default: the parent of this checkout)")
	reserve := fs.Bool("reserve", false, "set the checkouts named as arguments aside for a person")
	unreserve := fs.Bool("unreserve", false, "lift the reservation on the checkouts named as arguments")
	person := fs.String("for", "", "who the reservation is for (default: you)")
	why := fs.String("why", "", "why it is reserved")
	until := fs.String("until", "", "last day it is reserved: YYYY-MM-DD or a weekday (default: until lifted)")
	asJSON := fs.Bool("json", false, "JSON output")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if *root != "" {
		a.rootDir = *root
	}

	switch {
	case *reserve && *unreserve:
		return fmt.Errorf("%w: --reserve and --unreserve are separate calls", ErrUsage)
	case *reserve:
		return a.reserve(ctx, pos, *person, *why, *until)
	case *unreserve:
		return a.unreserve(ctx, pos)
	}

	dirs, err := checkout.Scan(ctx, a.root())
	if err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	rows, err := a.checkoutRows(ctx, dirs)
	if err != nil {
		return err
	}

	if *asJSON {
		return a.json(rows)
	}

	a.printf("%s\n", a.root())

	for k := range rows {
		a.printf("%s\n", a.checkoutText(&rows[k], nameWidth(rows), true))
	}

	return nil
}

// resolveCheckout answers the real path of a checkout named relative to the root, or as typed.
func (a *app) resolveCheckout(name string) (string, error) {
	p := name
	if !filepath.IsAbs(p) {
		p = filepath.Join(a.root(), name)
	}

	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Errorf("%w: %s is not a directory", ErrUsage, p)
	}

	if info, err := os.Stat(resolved); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: %s is not a directory", ErrUsage, resolved)
	}

	return resolved, nil
}

func (a *app) reserve(ctx context.Context, names []string, person, why, until string) error {
	if err := need(names, "tk checkouts --reserve <dir>... [--for PERSON] [--why TEXT] [--until DAY]"); err != nil {
		return err
	}

	if person == "" {
		person = strings.TrimPrefix(humanActor(a.env.Getenv), "user:")
	}

	day, err := plan.ParseDue(until, a.now())
	if err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	for _, name := range names {
		path, err := a.resolveCheckout(name)
		if err != nil {
			return err
		}

		if err := a.st.Reserve(ctx, a.actor, a.proj.Key, store.Reservation{
			Path: path, Person: person, Reason: why, Until: day,
		}); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}

		a.printf("reserved %s for %s\n", path, person)
	}

	return nil
}

func (a *app) unreserve(ctx context.Context, names []string) error {
	if err := need(names, "tk checkouts --unreserve <dir>..."); err != nil {
		return err
	}

	for _, name := range names {
		path, err := a.resolveCheckout(name)
		if err != nil {
			return err
		}

		found, err := a.st.Unreserve(ctx, a.actor, a.proj.Key, path)
		if err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}

		if !found {
			return fmt.Errorf("%w: %s has no reservation", store.ErrNotFound, path)
		}

		a.printf("unreserved %s\n", path)
	}

	return nil
}

// checkoutText writes a checkout's state on one line, plus one line per holder past the first.
// With git it adds the branch and clean or dirty.
func (a *app) checkoutText(row *checkout.Row, width int, git bool) string {
	var b strings.Builder

	state, detail := "free", ""

	switch {
	case row.Reserved != nil && !row.Lapsed:
		state, detail = "reserved", reservationText(row.Reserved)
	case row.Reserved != nil:
		state, detail = "lapsed", reservationText(row.Reserved)
	}

	if len(row.Holders) > 0 {
		if state == "free" {
			state = "held"
		}

		detail = strings.TrimSpace(detail + "  " + a.holderLine(&row.Holders[0]))
	}

	fmt.Fprintf(&b, "  %-*s  %-8s  %s", width, filepath.Base(row.Path), state, detail)

	if git {
		clean := "clean"
		if row.Dirty {
			clean = "dirty"
		}

		fmt.Fprintf(&b, "  [%s %s]", row.Branch, clean)
	}

	for k := 1; k < len(row.Holders); k++ {
		fmt.Fprintf(&b, "\n  %-*s  %-8s  %s", width, "", "", a.holderLine(&row.Holders[k]))
	}

	return b.String()
}

func reservationText(r *store.Reservation) string {
	s := r.Person
	if r.Reason != "" {
		s += ": " + r.Reason
	}

	if r.Until != "" {
		s += " (until " + r.Until + ")"
	}

	return s
}

func (a *app) holderLine(h *checkout.Holder) string {
	s := shortActor(h.Actor)
	if h.Issue != "" {
		s += " on " + h.Issue
	}

	s += " since " + plan.Ago(a.now(), h.Since) + " ago"
	if h.Stale != "" {
		s += " STALE: " + h.Stale
	}

	return s
}

// checkoutsText writes the held and reserved checkouts beside this one, when there are any.
func (a *app) checkoutsText(b *strings.Builder, rows []checkout.Row) {
	if len(rows) == 0 {
		return
	}

	fmt.Fprintf(b, "Checkouts held or reserved: %d (tk checkouts)\n", len(rows))

	for k := range rows {
		fmt.Fprintf(b, "%s\n", a.checkoutText(&rows[k], nameWidth(rows), false))
	}
}

func nameWidth(rows []checkout.Row) int {
	width := 0
	for k := range rows {
		width = max(width, len(filepath.Base(rows[k].Path)))
	}

	return width
}
