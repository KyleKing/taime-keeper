package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/checkout"
	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/pulls"
	"github.com/kyleking/taime-keeper/internal/store"
)

// ErrTooManyPRs is returned when new work is started while more open PRs need an agent than pulls.Limit.
var ErrTooManyPRs = errors.New("finish open PRs first")

const (
	// Bounds reading every open PR, which takes about six seconds for sixty.
	prTimeout = 30 * time.Second
	// How old the saved PR state may be for every command but tk next, which reads it again.
	prMaxAge = 10 * time.Minute
	// Reads only the saved PR state, for hooks that must not wait on GitHub.
	anyAge = time.Duration(math.MaxInt64)
	// The priority of the chore tk start makes for a PR, ahead of the default.
	prPriority = 1
)

// prSnapshot is the saved PR state, kept beside the database so sessions share one GitHub read.
type prSnapshot struct {
	At  time.Time  `json:"at"`
	PRs []pulls.PR `json:"prs"`
}

// prRepos answers the GitHub repositories (owner/name) whose PRs belong to this plan: the
// project's own, or those of the checkouts in its directory when it spans several.
func (a *app) prRepos(ctx context.Context) []string {
	keys := []string{a.proj.Key}

	if filepath.IsAbs(a.proj.Key) {
		dirs, err := checkout.List(a.proj.Key)
		if err != nil {
			return nil
		}

		keys = checkout.Remotes(ctx, dirs)
	}

	var repos []string

	for _, k := range keys {
		if name, ok := strings.CutPrefix(k, "github.com/"); ok {
			repos = append(repos, name)
		}
	}

	slices.Sort(repos)

	return slices.Compact(repos)
}

func (a *app) prPath() (string, error) {
	db, err := store.DefaultPath()
	if err != nil {
		return "", err //nolint:wrapcheck // already wrapped
	}

	h := fnv.New32a()
	_, _ = h.Write([]byte(a.proj.Key))

	return filepath.Join(filepath.Dir(db), fmt.Sprintf("prs-%08x.json", h.Sum32())), nil
}

// board answers what every open PR needs, from GitHub when the saved state is older than maxAge.
// It is nil when the project has no GitHub repository or nothing is known. A failed read
// warns and answers the saved state, whose time every view prints.
func (a *app) board(ctx context.Context, maxAge time.Duration) *pulls.Board {
	path, err := a.prPath()
	if err != nil {
		a.warnf("reading open PRs: %v", err)

		return nil
	}

	var saved prSnapshot
	if raw, err := os.ReadFile(path); err == nil { //nolint:gosec // G304: tk's own file beside its database
		if err := json.Unmarshal(raw, &saved); err != nil {
			a.warnf("reading %s: %v", path, err)
		}
	}

	if a.now().Sub(saved.At) > maxAge && !a.offline {
		if fresh := a.fetchPRs(ctx, path); fresh != nil {
			saved = *fresh
		}
	}

	if saved.At.IsZero() {
		return nil
	}

	b := pulls.Sort(saved.PRs, a.prPlan(ctx), a.now())
	b.At = saved.At

	if repo := a.repo(ctx); repo != "" {
		slices.SortStableFunc(b.Move, func(x, y pulls.Row) int { return away(&x, repo) - away(&y, repo) })
	}

	return b
}

// repo answers the repository (owner/name) of the checkout this command runs in, or "".
func (a *app) repo(ctx context.Context) string {
	return strings.TrimPrefix(checkout.Remotes(ctx, []checkout.Dir{{Path: a.proj.Worktree}})[0], "github.com/")
}

// away is 1 for a PR the checkout of repo cannot work on, so a lane sees its own PRs first.
func away(r *pulls.Row, repo string) int {
	if strings.EqualFold(r.PR.Repo, repo) {
		return 0
	}

	return 1
}

func (a *app) fetchPRs(ctx context.Context, path string) *prSnapshot {
	repos := a.prRepos(ctx)
	if len(repos) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, prTimeout)
	defer cancel()

	prs, err := pulls.Fetch(ctx, repos)
	if err != nil {
		a.warnf("reading open PRs: %v", err)

		return nil
	}

	s := &prSnapshot{At: a.now(), PRs: prs}
	if err := writeFile(path, s); err != nil {
		a.warnf("saving open PRs: %v", err)
	}

	return s
}

// writeFile replaces path in one step, so another session never reads half of it.
func writeFile(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encoding %s: %w", path, err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}

	_, werr := tmp.Write(raw)
	if err := errors.Join(werr, tmp.Close()); err != nil {
		return fmt.Errorf("writing %s: %w", path, errors.Join(err, os.Remove(tmp.Name())))
	}

	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}

	return nil
}

// prPlan answers which PRs an agent has claimed and which wait on a person's answer.
func (a *app) prPlan(ctx context.Context) pulls.Plan {
	p := pulls.Plan{Parked: map[string]string{}, Taken: map[string]pulls.Claim{}, Live: map[string]bool{}}
	idle := map[string]string{}

	held, err := a.st.ListIssues(ctx, store.Filter{
		Project: a.proj.Key, Statuses: []store.Status{store.StatusInProgress, store.StatusWaiting},
	})
	if err != nil {
		a.warnf("reading claimed and parked PRs: %v", err)

		return p
	}

	open, err := a.st.Questions(ctx, store.QuestionFilter{Project: a.proj.Key, Open: true})
	if err != nil {
		a.warnf("reading questions: %v", err)
	}

	for k := range held {
		i := &held[k]

		for _, url := range a.linkedPRs(ctx, i.ID) {
			switch {
			case i.Status == store.StatusInProgress:
				if i.StateSince.After(p.Taken[url].At) {
					p.Taken[url] = pulls.Claim{At: i.StateSince, Issue: i.ID}
				}

				if _, seen := idle[i.Assignee]; !seen {
					idle[i.Assignee] = a.actorIdle(ctx, i.Assignee, i.StateSince)
				}

				p.Live[url] = p.Live[url] || idle[i.Assignee] == ""
			case i.WaitOn == store.WaitHuman:
				p.Parked[url] = parkedQuestion(i, open)
			}
		}
	}

	return p
}

func parkedQuestion(i *store.Issue, open []store.Question) string {
	for k := range open {
		if open[k].IssueID == i.ID {
			return i.ID + ": " + open[k].Question
		}
	}

	return i.ID + ": " + i.Title
}

func (a *app) linkedPRs(ctx context.Context, id string) []string {
	full, err := a.st.GetIssue(ctx, id)
	if err != nil {
		return nil
	}

	var urls []string

	for _, l := range full.Links {
		if r, ok := plan.ParseRef(l.URL); ok && l.Kind == "pr" {
			urls = append(urls, fmt.Sprintf("https://github.com/%s/%s/pull/%d", r.Owner, r.Repo, r.Number))
		}
	}

	return urls
}

// guardNewWork refuses to start work that no open PR and no earlier claim belongs to while the
// board is full and holds a PR this checkout can take, unless --new says why it goes first.
// An empty id is an issue not yet made.
func (a *app) guardNewWork(ctx context.Context, id string) error {
	if a.newWork != "" {
		return nil
	}

	b := a.board(ctx, prMaxAge)
	if b == nil || len(b.Move) == 0 || a.startedOrInReview(ctx, id, b) {
		return nil
	}

	if repo := a.repo(ctx); repo != "" && away(&b.Move[0], repo) == 1 {
		return nil
	}

	if !b.Full() {
		a.warnf("open PRs: %s; first: %s", moveText(b), nextText(&b.Move[0]))

		return nil
	}

	return fmt.Errorf("%w: %s. Take %s (tk start %s), or another from tk next. %s", ErrTooManyPRs, moveText(b),
		nextText(&b.Move[0]), b.Move[0].PR.Ref(), newHint)
}

const (
	newReasons = "the user asked, a step the user has to do, customer harm, a broken deploy, or a lane no PR fits"
	newHint    = "New work may still start with --new \"<which>\": " + newReasons
)

func (a *app) startedOrInReview(ctx context.Context, id string, b *pulls.Board) bool {
	if id == "" {
		return false
	}

	i, err := a.st.GetIssue(ctx, id)
	if err != nil {
		return false
	}

	if i.StartedAt != nil {
		return true
	}

	linked := a.linkedPRs(ctx, id)

	return slices.ContainsFunc(slices.Concat(b.Move, b.Ask, b.Wait), func(r pulls.Row) bool {
		return slices.Contains(linked, r.PR.URL)
	})
}

func moveText(b *pulls.Board) string {
	return fmt.Sprintf("%d to move, %d of them past draft (limit %d)", len(b.Move), b.Load(), pulls.Limit)
}

func nextText(r *pulls.Row) string { return r.PR.Ref() + ": " + r.Action }

func cmdNext(ctx context.Context, a *app, args []string) error {
	fs := a.flags("next", "[-n N] [--json]")
	n := fs.Int("n", 0, "show only the first N PRs to move (default: all)")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	a.reconcile(ctx, true)

	if _, err := a.releaseStaleClaims(ctx); err != nil {
		return err
	}

	b := a.board(ctx, 0)
	if b == nil {
		b = &pulls.Board{At: a.now()}
	}

	if *asJSON {
		return a.json(b)
	}

	a.printf("%s", a.boardText(ctx, b, *n))

	g, err := a.graph(ctx, false)
	if err != nil {
		return err
	}

	ready := g.Ready()
	a.printf("%s%s", a.handedOffText(ready), a.newWorkText(b, ready))

	return nil
}

// handedOffText lists ready issues another session left, lapsed claims included, so any lane picks them up.
func (a *app) handedOffText(ready []store.Issue) string {
	var b strings.Builder

	for k := range ready {
		if ready[k].Handoff == nil {
			continue
		}

		if b.Len() == 0 {
			b.WriteString("\nHanded off, ready for any lane; take one with tk start <id>\n")
		}

		fmt.Fprintf(&b, "  %s\n%s", a.line(&ready[k]), handoffText(ready[k].Handoff, nil, a.now()))
	}

	return b.String()
}

// boardText writes the PRs an agent moves, then the questions for a person, then what only waits.
func (a *app) boardText(ctx context.Context, b *pulls.Board, n int) string {
	var out strings.Builder

	fmt.Fprintf(&out, "Open PRs at %s: %d · %s · %d to ask about · %d already moving\n",
		localTime(b.At).Format("15:04"), b.Open(), moveText(b), len(b.Ask), len(b.Wait))

	lanes := a.prLanes(ctx)

	if len(b.Move) > 0 {
		out.WriteString("\nMove these first, nearest to merged at the top; take one with tk start <repo#N>\n")
	}

	for k := range b.Move {
		if n > 0 && k == n {
			fmt.Fprintf(&out, "  … %d more\n", len(b.Move)-k)

			break
		}

		r := &b.Move[k]
		a.rowText(&out, r)

		if lane := lanes[r.PR.Repo+"\x00"+r.PR.Branch]; lane != "" {
			fmt.Fprintf(&out, "  (in %s)", lane)
		}

		if len(r.Holds) > 0 {
			fmt.Fprintf(&out, "  holds %s", strings.Join(r.Holds, ", "))
		}

		out.WriteString("\n")
	}

	if len(b.Ask) > 0 {
		out.WriteString("\nAsk about these now; they count against no lane\n")
	}

	for k := range b.Ask {
		a.rowText(&out, &b.Ask[k])
		out.WriteString("\n")
		stepsText(&out, b.Ask[k].Steps)
	}

	if len(b.Wait) > 0 {
		out.WriteString("\nAlready moving\n")
	}

	for k := range b.Wait {
		a.rowText(&out, &b.Wait[k])
		out.WriteString("\n")
	}

	return out.String()
}

func (a *app) rowText(out *strings.Builder, r *pulls.Row) {
	const refWidth, agoWidth, titleWidth = 11, 7, 60

	fmt.Fprintf(out, "  %-*s %-*s %s · %s", refWidth, r.PR.Ref(), agoWidth, plan.Ago(a.now(), r.Since), r.Action,
		trunc(r.PR.Title, titleWidth))

	if r.Unowned {
		fmt.Fprintf(out, " · unowned for %s", plan.Ago(a.now(), r.Since))
	}
}

// stepsText writes what to put in front of the person, one line each.
func stepsText(out *strings.Builder, steps []string) {
	const shown, width = 5, 200

	for k, s := range steps {
		if k == shown {
			fmt.Fprintf(out, "      … %d more in the PR\n", len(steps)-k)

			return
		}

		fmt.Fprintf(out, "      - %s\n", trunc(s, width))
	}
}

// newWorkText names the next new item, and whether open PRs go ahead of it.
func (a *app) newWorkText(b *pulls.Board, ready []store.Issue) string {
	if len(ready) == 0 {
		return "\nNew work: nothing ready\n"
	}

	s := "\nNew work, for a lane with no PR above to take: " + a.line(&ready[0]) + "\n"
	if b.Full() {
		s += fmt.Sprintf("  Refused in other lanes until %d more PRs are taken. %s\n", b.Load()-pulls.Limit, newHint)
	}

	return s
}

// claimPR answers the open issue for a PR named owner/repo#N, repo#N, or by URL, making a chore
// when none covers that PR alone. It is "" when ref does not name a PR.
func (a *app) claimPR(ctx context.Context, ref string) (string, error) {
	if !strings.ContainsAny(ref, "#/") {
		return "", nil
	}

	var pr *pulls.PR

	if b := a.board(ctx, prMaxAge); b != nil {
		rows := slices.Concat(b.Move, b.Ask, b.Wait)
		for k := range rows {
			p := &rows[k].PR
			if ref == p.URL || ref == p.Ref() || ref == fmt.Sprintf("%s#%d", p.Repo, p.Number) {
				pr = p
			}
		}
	}

	if pr == nil {
		return "", fmt.Errorf("%w: %s is not an open PR in tk next", store.ErrNotFound, ref)
	}

	g, err := a.graph(ctx, false)
	if err != nil {
		return "", err
	}

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Status != store.StatusClosed && slices.Equal(a.linkedPRs(ctx, i.ID), []string{pr.URL}) {
			return i.ID, nil
		}
	}

	i, err := a.st.CreateIssue(ctx, a.actor, store.NewIssue{
		Project: a.proj.Key, Repo: "github.com/" + strings.ToLower(pr.Repo), Type: store.TypeChore,
		Title: "Land " + pr.Ref() + ": " + pr.Title, Priority: prPriority,
	})
	if err != nil {
		return "", err //nolint:wrapcheck // store errors carry context
	}

	_, err = a.st.AddLink(ctx, a.actor, i.ID, store.Link{Kind: "pr", URL: pr.URL})

	return i.ID, err //nolint:wrapcheck // store errors carry context
}

// prLanes answers which sibling checkout has each PR's branch, keyed by repository and branch.
func (a *app) prLanes(ctx context.Context) map[string]string {
	dirs, err := checkout.Scan(ctx, a.root())
	if err != nil {
		return nil
	}

	lanes := map[string]string{}

	for k, remote := range checkout.Remotes(ctx, dirs) {
		name := filepath.Base(dirs[k].Path)
		if dirs[k].Dirty {
			name += ", dirty"
		}

		lanes[strings.TrimPrefix(remote, "github.com/")+"\x00"+dirs[k].Branch] = name
	}

	return lanes
}

// prLine is the one-line summary other views lead with, or "" when no PR needs an agent or a person.
func prLine(b *pulls.Board) string {
	if b == nil || len(b.Move)+len(b.Ask) == 0 {
		return ""
	}

	s := fmt.Sprintf("Open PRs at %s: %d to move, %d to ask about (tk next)", localTime(b.At).Format("15:04"),
		len(b.Move), len(b.Ask))
	if len(b.Move) > 0 {
		s += " · first: " + nextText(&b.Move[0])
	}

	if b.Full() {
		s += fmt.Sprintf(" · past the limit of %d, so these go before new work", pulls.Limit)
	}

	return s + "\n"
}
