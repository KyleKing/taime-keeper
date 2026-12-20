package pulls_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kyleking/taime-keeper/internal/pulls"
)

var now = time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)

// pr is an approved, green PR whose head is two hours old, changed by edits.
func pr(number int, edits ...func(*pulls.PR)) pulls.PR {
	p := pulls.PR{
		Repo: "acme/rocket", Number: number, URL: url(number), Branch: "b" + strconv.Itoa(number), Base: "main",
		Approved: true, HeadAt: now.Add(-2 * time.Hour), ReviewedAt: now.Add(-time.Hour),
	}
	for _, e := range edits {
		e(&p)
	}

	return p
}

func url(number int) string {
	return "https://github.com/acme/rocket/pull/" + strconv.Itoa(number)
}

func unapproved(p *pulls.PR) { p.Approved = false }

func TestSort_NamesWhoMovesEachPRAndHow(t *testing.T) {
	t.Parallel()

	parked := pulls.Plan{Parked: map[string]string{url(1): "keep 5 GB?"}}
	taken := func(ago time.Duration) pulls.Plan {
		return pulls.Plan{Taken: map[string]pulls.Claim{url(1): {At: now.Add(-ago), Issue: "tk-1"}}}
	}

	tests := []struct {
		plan pulls.Plan
		edit func(*pulls.PR)
		name string
		list string
		want string
	}{
		{name: "approved and green", list: "move", want: "queue it"},
		{
			name: "claimed but already mergeable still shows", list: "move", want: "queue it",
			plan: taken(time.Minute),
		},
		{
			name: "approved with a finding", list: "move", want: "answer 1 finding",
			edit: func(p *pulls.PR) { p.Findings = 1 },
		},
		{
			name: "claimed after the review", list: "wait", want: "an agent has it (tk-1): answer 1 finding",
			edit: func(p *pulls.PR) { p.Findings = 1 }, plan: taken(30 * time.Minute),
		},
		{
			name: "reviewed again after the claim", list: "move", want: "answer 1 finding",
			edit: func(p *pulls.PR) { p.Findings = 1 }, plan: taken(70 * time.Minute),
		},
		{
			name: "claimed and abandoned", list: "move", want: "answer 1 finding",
			edit: func(p *pulls.PR) { p.Findings, p.ReviewedAt = 1, time.Time{} }, plan: taken(100 * time.Minute),
		},
		{
			name: "conflict", list: "move", want: "resolve the conflict",
			edit: func(p *pulls.PR) { p.Conflict = true }, plan: pulls.Plan{},
		},
		{
			name: "checks stuck", list: "move", want: "unstick CI: e2e",
			edit: func(p *pulls.PR) { p.Pending = []string{"e2e"} },
		},
		{
			name: "checks running", list: "wait", want: "CI is running",
			edit: func(p *pulls.PR) { p.Pending, p.HeadAt = []string{"e2e"}, now.Add(-time.Minute) },
		},
		{
			name: "review never came", list: "move", want: "find out why no review came",
			edit: func(p *pulls.PR) { p.Approved, p.ReviewedAt = false, time.Time{} },
		},
		{name: "reviewed, needs a peer", list: "ask", want: "needs a person's approval", edit: unapproved},
		{
			name: "steps for a person", list: "ask", want: "approved, but a person settles these steps first",
			edit: func(p *pulls.PR) { p.Steps = []string{"set the token"} },
		},
		{name: "parked on a question", list: "ask", want: "parked on a question for the user", plan: parked},
		{
			name: "a parked PR still owes its findings an answer", list: "move", want: "answer 2 findings",
			edit: func(p *pulls.PR) { p.Findings = 2 }, plan: parked,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := pr(1)
			if tt.edit != nil {
				tt.edit(&p)
			}

			b := pulls.Sort([]pulls.PR{p}, tt.plan, now)

			rows := map[string][]pulls.Row{"move": b.Move, "ask": b.Ask, "wait": b.Wait}[tt.list]
			if len(rows) != 1 || rows[0].Action != tt.want {
				t.Errorf("want %q under %s, got move %v, ask %v, wait %v", tt.want, tt.list, b.Move, b.Ask, b.Wait)
			}
		})
	}
}

func TestSort_MergesAStackAsOneUnit(t *testing.T) {
	t.Parallel()

	on := func(base string) func(*pulls.PR) { return func(p *pulls.PR) { p.Base = base } }
	red := func(p *pulls.PR) { p.Failed = []string{"lint"} }

	b := pulls.Sort([]pulls.PR{pr(1), pr(2, on("b1")), pr(3, on("b2"))}, pulls.Plan{}, now)
	if len(b.Move) != 1 || !strings.Contains(b.Move[0].Action, "rocket#1, rocket#2, rocket#3") ||
		b.Move[0].PR.Number != 3 {
		t.Errorf("a ready stack should queue once, from its top: %v", b.Move)
	}

	b = pulls.Sort([]pulls.PR{pr(4, red), pr(1), pr(2, on("b1"), red)}, pulls.Plan{}, now)
	if len(b.Move) != 2 || b.Move[0].PR.Number != 2 || len(b.Move[0].Holds) != 1 {
		t.Errorf("the PR holding a finished one should lead the other red PR: %v", b.Move)
	}

	if len(b.Wait) != 1 || !strings.Contains(b.Wait[0].Action, "after rocket#2") {
		t.Errorf("a ready PR should wait for its stack: %v", b.Wait)
	}
}

func TestSort_StalePRsRankAheadOfFreshOnes(t *testing.T) {
	t.Parallel()

	draft := func(p *pulls.PR) {
		p.Draft, p.HeadAt, p.ReviewedAt = true, now.Add(-19*time.Hour), time.Time{}
	}

	for _, live := range []bool{false, true} {
		t.Run("held by a live session="+strconv.FormatBool(live), func(t *testing.T) {
			t.Parallel()

			b := pulls.Sort([]pulls.PR{pr(1), pr(2, draft)}, pulls.Plan{Live: map[string]bool{url(2): live}}, now)

			if len(b.Move) != 2 || b.Move[0].PR.Number != 2 || !b.Move[0].Stale || b.Move[0].Unowned == live {
				t.Errorf("a draft waiting 19h should lead a PR an hour into queueing, unowned=%v: %+v", !live, b.Move)
			}

			if b.Move[1].Stale {
				t.Errorf("an hour-old PR is not stale: %+v", b.Move[1])
			}
		})
	}
}
