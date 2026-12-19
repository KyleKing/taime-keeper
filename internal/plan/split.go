package plan

import (
	"slices"
	"time"

	"github.com/kyleking/taime-keeper/internal/store"
)

// Category is which share of the week an issue's time counts toward.
type Category string

// Categories. Goal work sits under a milestone (or is an issue) labeled with one of GoalLabels;
// everything else (chores, bugs, CVEs, alarm causes, fixes, and the "outside the update"
// milestone) is maintenance.
const (
	Goals       Category = "goals"
	Maintenance Category = "maintenance"
)

// GoalLabels mark the milestones whose work counts as goals.
var GoalLabels = []string{"goal", "reliability-update"}

// Category answers whether id, or any issue above it, carries a goal label.
func (g *Graph) Category(id string) Category {
	for seen := map[string]bool{}; id != "" && !seen[id]; id = g.parent[id] {
		seen[id] = true

		if i := g.byID[id]; i != nil && slices.ContainsFunc(i.Labels, isGoalLabel) {
			return Goals
		}
	}

	return Maintenance
}

func isGoalLabel(l string) bool { return slices.Contains(GoalLabels, l) }

// Split is the week's time by category, against the share meant for goals.
type Split struct {
	Since time.Time `json:"since"`
	// SpentMin is active time accrued since Since.
	SpentMin map[Category]float64 `json:"spent_min"`
	// PlannedMin is the active estimate of leaves still open or closed since Since.
	PlannedMin map[Category]float64 `json:"planned_min"`
	// GoalTarget is the percent of time meant for goals.
	GoalTarget int `json:"goal_target"`
}

// GoalShare answers the percent of m that went to goals, and false when m is empty.
func GoalShare(m map[Category]float64) (int, bool) {
	total := m[Goals] + m[Maintenance]
	if total <= 0 {
		return 0, false
	}

	const percent = 100

	return int(m[Goals]/total*percent + 0.5), true //nolint:mnd // round to nearest
}

// WeekStart answers the start of now's week: Monday at midnight, local time.
func WeekStart(now time.Time) time.Time {
	day := now.Local() //nolint:gosmopolitan // the week is the user's
	start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())

	return start.AddDate(0, 0, -(int(start.Weekday())+6)%7) //nolint:mnd // days since Monday
}

// Split adds up the time from since to now by category, given each issue's active seconds at
// since in activeAt (none when missing).
func (g *Graph) Split(since, now time.Time, activeAt map[string]int64, goalTarget int) Split {
	s := Split{
		Since: since, GoalTarget: goalTarget,
		SpentMin: map[Category]float64{}, PlannedMin: map[Category]float64{},
	}

	for k := range g.Issues {
		i := &g.Issues[k]
		c := g.Category(i.ID)

		active, _ := i.Elapsed(now)
		if spent := active - activeAt[i.ID]; spent > 0 {
			s.SpentMin[c] += float64(spent) / secPerMin
		}

		closedBefore := i.ClosedAt != nil && i.ClosedAt.Before(since)
		if g.Leaf(i) && i.EstActiveMin != nil && i.Status != store.StatusDeferred && !closedBefore {
			s.PlannedMin[c] += float64(*i.EstActiveMin)
		}
	}

	return s
}
