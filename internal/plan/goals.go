package plan

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/store"
)

// dueLayout is how a due date is stored and typed.
const dueLayout = "2006-01-02"

// ParseDue reads a due date typed as YYYY-MM-DD or a weekday name ("fri",
// "Friday": the next such day, today included) and answers it as YYYY-MM-DD.
// "" and "none" answer "", no due date.
func ParseDue(v string, now time.Time) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" || v == "none" {
		return "", nil
	}

	//nolint:gosmopolitan // due days are the user's
	if d, err := time.ParseInLocation(dueLayout, v, time.Local); err == nil {
		return d.Format(dueLayout), nil
	}

	today := now.In(time.Local) //nolint:gosmopolitan // due days are the user's
	for ahead := range 7 {
		day := today.AddDate(0, 0, ahead)
		name := strings.ToLower(day.Weekday().String())

		if len(v) >= 3 && strings.HasPrefix(name, v) {
			return day.Format(dueLayout), nil
		}
	}

	return "", fmt.Errorf("%w: due %q (want YYYY-MM-DD, a weekday like fri, or none)", store.ErrInvalid, v)
}

// DueEnd answers the end of a YYYY-MM-DD due day in local time.
func DueEnd(due string) (time.Time, bool) {
	d, err := time.ParseInLocation(dueLayout, due, time.Local) //nolint:gosmopolitan // due days are the user's
	if err != nil {
		return time.Time{}, false
	}

	return d.AddDate(0, 0, 1), true
}

// Risk is how an open issue with a due date stands against its forecast.
type Risk string

// Risks, worst first. OnTrack is also the value for an issue with no due date.
const (
	Late      Risk = "late"
	Unplanned Risk = "no work tracked"
	AtRisk    Risk = "at risk"
	OnTrack   Risk = ""
)

// Goal is one milestone (or any issue with a due date) with its progress,
// projected finish, and standing against its due date.
type Goal struct {
	ETA    time.Time `json:"eta"`
	DueEnd time.Time `json:"due_end,omitzero"`
	Risk   Risk      `json:"risk,omitempty"`
	Progress
	Depth int `json:"depth"`
}

// Planned reports whether any work is tracked under the goal, so its ETA means something.
func (g *Goal) Planned() bool { return g.Leaves > 0 || g.Issue.Type != store.TypeMilestone }

// Goal answers id's progress, ETA, and risk. The ETA is the later of its
// critical-path finish and its own remaining active work spread over the
// forecast's slots, so a milestone is not promised faster than its agents can work.
func (g *Graph) Goal(id string, f *Forecast) Goal {
	p := g.Progress(id, f)
	active := p.ActiveMin

	if i := g.byID[id]; i != nil && g.Leaf(i) {
		active = f.Remaining[id].Active
	}

	in := math.Max(f.Finish(id), active/float64(f.Slots))
	goal := Goal{Progress: p, ETA: f.at.Add(time.Duration(in * float64(time.Minute))).Truncate(time.Minute)}

	end, ok := DueEnd(p.Issue.Due)
	if !ok || p.Issue.Status == store.StatusClosed {
		return goal
	}

	goal.DueEnd = end

	switch {
	case !f.at.Before(end):
		goal.Risk = Late
	case !goal.Planned():
		goal.Risk = Unplanned
	case goal.ETA.After(end):
		goal.Risk = AtRisk
	}

	return goal
}

// Goals answers every open milestone as a tree, parents before children,
// with siblings ordered by priority, then due date (undated last), then age.
func (g *Graph) Goals(f *Forecast) []Goal {
	isOpenMilestone := func(id string) bool {
		i := g.byID[id]

		return i != nil && i.Type == store.TypeMilestone && i.Status != store.StatusClosed
	}

	var roots []*store.Issue

	for k := range g.Issues {
		if i := &g.Issues[k]; isOpenMilestone(i.ID) && !isOpenMilestone(g.parent[i.ID]) {
			roots = append(roots, i)
		}
	}

	var out []Goal

	var walk func(level []*store.Issue, depth int)

	walk = func(level []*store.Issue, depth int) {
		sortGoals(level)

		for _, i := range level {
			goal := g.Goal(i.ID, f)
			goal.Depth = depth
			out = append(out, goal)

			var kids []*store.Issue

			for _, c := range g.children[i.ID] {
				if isOpenMilestone(c) {
					kids = append(kids, g.byID[c])
				}
			}

			walk(kids, depth+1)
		}
	}

	walk(roots, 0)

	return out
}

func sortGoals(v []*store.Issue) {
	sort.SliceStable(v, func(a, b int) bool {
		x, y := v[a], v[b]

		switch {
		case x.Priority != y.Priority:
			return x.Priority < y.Priority
		case x.Due != y.Due:
			return y.Due == "" || x.Due != "" && x.Due < y.Due
		default:
			return x.CreatedAt.Before(y.CreatedAt)
		}
	})
}

// AtRisk answers every open issue with a due date that is late, at risk, or
// has no work tracked, worst first, then by due date.
func (g *Graph) AtRisk(f *Forecast) []Goal {
	rank := map[Risk]int{Late: 0, Unplanned: 1, AtRisk: 2} //nolint:mnd // order of severity

	var out []Goal

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Due == "" || i.Status == store.StatusClosed {
			continue
		}

		if goal := g.Goal(i.ID, f); goal.Risk != OnTrack {
			out = append(out, goal)
		}
	}

	sort.SliceStable(out, func(a, b int) bool {
		if ra, rb := rank[out[a].Risk], rank[out[b].Risk]; ra != rb {
			return ra < rb
		}

		return out[a].DueEnd.Before(out[b].DueEnd)
	})

	return out
}
