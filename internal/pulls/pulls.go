// Package pulls works out what each open pull request needs next: an action an agent
// can take, a question for a person, or nothing until CI, review, or the merge queue moves.
package pulls

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Limit is how many ready PRs may wait for an agent before new work is refused. Over 398 merged
// PRs (2026-12-16 to 18), past 20 waiting, PRs opened faster than they merged.
const Limit = 20

const (
	// How long a push may wait for its first review before that needs an agent.
	reviewGrace = 30 * time.Minute
	// How long checks may stay pending before that needs an agent.
	ciGrace = time.Hour
	// How long a claim hides a PR on which nothing has happened since.
	claimLife = 90 * time.Minute
	// How long a PR may wait on an agent before it ranks ahead of those that waited less.
	staleAfter = 2 * time.Hour
)

// Claim is a tk issue an agent is working on.
type Claim struct {
	At    time.Time
	Issue string
}

// Plan is what tk knows about the PRs, keyed by URL.
type Plan struct {
	// Parked holds the question for each PR whose issue waits on a person.
	Parked map[string]string
	// Taken holds the newest claim on each PR whose issue is in progress.
	Taken map[string]Claim
	// Live holds each PR whose in-progress issue a live session holds.
	Live map[string]bool
}

// PR is the state of one open pull request, as far as its next step depends on it.
type PR struct {
	// HeadAt is when the head was committed or its newest check started, whichever is later.
	HeadAt time.Time `json:"head_at"`
	// ReviewedAt is when the newest review by someone other than the author arrived; zero for none.
	ReviewedAt time.Time `json:"reviewed_at,omitzero"`
	Repo       string    `json:"repo"` // owner/name
	Title      string    `json:"title"`
	URL        string    `json:"url"`
	Branch     string    `json:"branch"`
	Base       string    `json:"base"`
	// Failed and Pending name the head's checks in those states.
	Failed  []string `json:"failed_checks,omitempty"`
	Pending []string `json:"pending_checks,omitempty"`
	// Steps are the unticked checkboxes a person settles before the merge.
	Steps  []string `json:"steps,omitempty"`
	Number int      `json:"number"`
	// Findings counts unresolved review threads the author has not answered.
	Findings int `json:"findings"`
	// Unanswered is whether the newest review asked for changes and the author has not replied or pushed.
	Unanswered bool `json:"review_unanswered,omitempty"`
	Approved   bool `json:"approved"`
	Conflict   bool `json:"conflict"`
	Draft      bool `json:"draft"`
	Queued     bool `json:"queued"`
	// Unsettled is whether GitHub is still computing if the PR can merge.
	Unsettled bool `json:"merge_state_unknown,omitempty"`
	// Blocked is whether GitHub refuses the merge.
	Blocked bool `json:"blocked,omitempty"`
}

// Ref names the PR without its owner: hq#5452.
func (p *PR) Ref() string { return path.Base(p.Repo) + "#" + strconv.Itoa(p.Number) }

// Row is a PR with the one thing it needs next.
type Row struct {
	// Since is the last thing that happened to the PR, so its age is how long it has waited.
	Since  time.Time `json:"since"`
	Action string    `json:"action"`
	// Steps is what to put in front of the person, for a PR that waits on one.
	Steps []string `json:"ask,omitempty"`
	// Holds names the finished PRs of the same stack that cannot merge until this one is ready.
	Holds []string `json:"holds,omitempty"`
	PR    PR       `json:"pr"`
	rank  int
	// Stale is whether the PR has waited on an agent longer than staleAfter, which ranks it first.
	Stale bool `json:"stale,omitempty"`
	// Unowned is whether a stale PR has no live session holding it.
	Unowned bool `json:"unowned,omitempty"`
}

// Board sorts every open PR by who moves it next.
type Board struct {
	At time.Time `json:"at"` // when GitHub was read
	// Move lists the PRs an agent can act on and none has taken, nearest to merged first.
	Move []Row `json:"move"`
	// Ask lists the PRs only a person can unblock. They do not count toward Limit.
	Ask []Row `json:"ask"`
	// Wait lists the PRs already moving: an agent, CI, review, the merge queue, or their stack has them.
	Wait []Row `json:"wait"`
}

// Open is how many PRs are open.
func (b *Board) Open() int { return len(b.Move) + len(b.Ask) + len(b.Wait) }

// Load is how many of the PRs to move are past draft, which is what Limit was measured on.
func (b *Board) Load() int {
	n := 0

	for k := range b.Move {
		if !b.Move[k].PR.Draft {
			n++
		}
	}

	return n
}

// Full is whether more PRs wait for an agent than reviews and merges absorb.
func (b *Board) Full() bool { return b.Load() > Limit }

// who moves a PR next.
type who int

const (
	agent who = iota
	person
	machine
	ready // nothing left but to merge it, with the rest of its stack
)

// Ranks order the Move list by how close each action is to a merge.
const (
	rankQueue = iota
	rankApproved
	rankReview
	rankDraft
)

// Sort answers what every open PR needs.
func Sort(prs []PR, p Plan, now time.Time) *Board {
	b := &Board{At: now}
	rows := make([]Row, len(prs))
	movers := make([]who, len(prs))

	for k := range prs {
		rows[k], movers[k] = next(&prs[k], p.Parked[prs[k].URL], now)

		// A push or review after the claim ends it: the PR needs its next step.
		c := p.Taken[prs[k].URL]
		if movers[k] == agent && c.At.After(rows[k].Since) && now.Sub(c.At) < claimLife {
			movers[k], rows[k].Action = machine, "an agent has it ("+c.Issue+"): "+rows[k].Action
		}
	}

	for _, stack := range stacks(prs) {
		settleStack(rows, movers, stack)
	}

	for k := range rows {
		if (movers[k] == agent || movers[k] == ready) && now.Sub(rows[k].Since) > staleAfter {
			rows[k].Stale, rows[k].Unowned = true, !p.Live[prs[k].URL]
		}

		switch movers[k] {
		case person:
			b.Ask = append(b.Ask, rows[k])
		case machine:
			b.Wait = append(b.Wait, rows[k])
		case agent, ready:
			b.Move = append(b.Move, rows[k])
		}
	}

	for _, list := range [][]Row{b.Move, b.Ask, b.Wait} {
		slices.SortStableFunc(list, byUrgency)
	}

	return b
}

// byUrgency orders stale PRs first, then by how close each is to merged, how many finished PRs it
// holds up, and how long it has waited.
func byUrgency(x, y Row) int {
	if x.Stale != y.Stale {
		return boolRank(x.Stale) - boolRank(y.Stale)
	}

	if x.rank != y.rank {
		return x.rank - y.rank
	}

	if len(x.Holds) != len(y.Holds) {
		return len(y.Holds) - len(x.Holds)
	}

	return x.Since.Compare(y.Since)
}

// boolRank puts true first.
func boolRank(b bool) int {
	if b {
		return 0
	}

	return 1
}

// next answers the PR's own next step, ignoring the rest of its stack.
func next(p *PR, question string, now time.Time) (Row, who) {
	r := Row{PR: *p, Since: p.HeadAt, rank: rankReview}
	if p.ReviewedAt.After(r.Since) {
		r.Since = p.ReviewedAt
	}

	if p.Approved {
		r.rank = rankApproved
	}

	fix := repair(p)

	switch {
	case p.Queued:
		r.Action = "in the merge queue"

		return r, machine
	case question != "" && p.Findings == 0 && !p.Unanswered && len(p.Failed) == 0:
		r.Action, r.Steps = "parked on a question for the user", append([]string{question}, p.Steps...)

		return r, person
	case p.Draft:
		r.rank = rankDraft
		r.Action = "finish the draft or close it"

		if fix != "" {
			r.Action += ": " + fix
		}

		return r, agent
	case fix != "":
		r.Action = fix

		return r, agent
	}

	return unbroken(p, r, now)
}

// repair answers what is wrong with the PR that an agent can fix, or "".
func repair(p *PR) string {
	switch {
	case p.Conflict && p.Findings > 0:
		return "resolve the conflict, then answer " + findings(p.Findings)
	case p.Conflict:
		return "resolve the conflict"
	case p.Findings > 0:
		return "answer " + findings(p.Findings)
	case p.Unanswered:
		return "answer the review that asked for changes"
	case len(p.Failed) > 0:
		return "fix CI: " + someOf(p.Failed)
	}

	return ""
}

// unbroken answers the next step of a ready PR with no conflict, finding, or red check.
func unbroken(p *PR, r Row, now time.Time) (Row, who) {
	quiet := now.Sub(p.HeadAt)

	switch {
	case len(p.Pending) > 0 && quiet < ciGrace:
		r.Action = "CI is running"

		return r, machine
	case len(p.Pending) > 0:
		r.Action = "unstick CI: " + someOf(p.Pending)

		return r, agent
	case !p.Approved && quiet < reviewGrace:
		r.Action = "in review"

		return r, machine
	case !p.Approved && p.ReviewedAt.IsZero():
		r.Action = "find out why no review came"

		return r, agent
	case !p.Approved:
		r.Action, r.Steps = "needs a person's approval", append([]string{"Approve " + p.URL}, p.Steps...)

		return r, person
	case p.Unsettled:
		r.Action = "GitHub is working out if it can merge"

		return r, machine
	case len(p.Steps) > 0:
		r.Action, r.Steps = "approved, but a person settles these steps first", p.Steps

		return r, person
	case p.Blocked:
		r.Action = "find out why GitHub blocks the merge"

		return r, agent
	}

	r.rank, r.Action = rankQueue, "queue it"

	return r, ready
}

// settleStack merges a stack as one unit: its top PR carries the queue action once every
// PR is ready, and until then the ready ones wait and the rest say what they hold up.
func settleStack(rows []Row, movers []who, stack []int) {
	var done, open []string

	for _, k := range stack {
		if movers[k] == ready {
			done = append(done, rows[k].PR.Ref())
		} else if !rows[k].PR.Queued {
			open = append(open, rows[k].PR.Ref())
		}
	}

	for _, k := range stack {
		switch {
		case movers[k] != ready:
			rows[k].Holds = done
		case len(open) > 0:
			movers[k], rows[k].Action = machine, "ready, and merges with its stack after "+strings.Join(open, ", ")
		case len(stack) > 1 && isBase(rows, stack, k):
			movers[k], rows[k].Action = machine, "ready, and merges with the PR on top of it"
		case len(stack) > 1:
			rows[k].Action = "queue the stack from this PR: " + strings.Join(done, ", ")
		}
	}
}

func isBase(rows []Row, stack []int, k int) bool {
	return slices.ContainsFunc(stack, func(c int) bool { return stacked(&rows[c].PR, &rows[k].PR) })
}

func stacked(child, base *PR) bool { return child.Repo == base.Repo && child.Base == base.Branch }

// stacks groups the indexes of PRs joined by base branches, a lone PR in a group of its own.
func stacks(prs []PR) [][]int {
	var out [][]int

	seen := make([]bool, len(prs))

	for k := range prs {
		if seen[k] {
			continue
		}

		seen[k] = true
		group := []int{k}

		for at := 0; at < len(group); at++ {
			for j := range prs {
				if !seen[j] && (stacked(&prs[j], &prs[group[at]]) || stacked(&prs[group[at]], &prs[j])) {
					seen[j] = true

					group = append(group, j)
				}
			}
		}

		out = append(out, group)
	}

	return out
}

func findings(n int) string {
	if n == 1 {
		return "1 finding"
	}

	return strconv.Itoa(n) + " findings"
}

// someOf names the first two of names and counts the rest.
func someOf(names []string) string {
	const shown = 2
	if len(names) <= shown {
		return strings.Join(names, ", ")
	}

	return fmt.Sprintf("%s, and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
}
