// Package report holds the plan's current state as one value: what tk status
// prints, the SessionStart briefing injects, and the TUI draws.
package report

import (
	"time"

	"github.com/kyleking/taime-keeper/internal/checkout"
	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/pulls"
	"github.com/kyleking/taime-keeper/internal/store"
)

// Report is everything tk status shows, computed once for text, JSON, the
// SessionStart briefing, the TUI, and forecast snapshots.
type Report struct {
	Generated time.Time      `json:"generated"`
	Forecast  *plan.Forecast `json:"forecast"`
	Counts    map[string]int `json:"counts"`
	// Released maps an issue whose claim was just released to why its holder looked gone.
	Released map[string]string `json:"released_claims,omitempty"`
	// Merged maps an in-progress or waiting issue closed because its linked PRs merged to the close reason.
	Merged map[string]string `json:"closed_merged,omitempty"`
	// Woken maps a deferred issue reopened because its trigger fired to why.
	Woken      map[string]string `json:"reopened_deferred,omitempty"`
	Graph      *plan.Graph       `json:"-"`
	Project    string            `json:"project"`
	Goals      []plan.Goal       `json:"goals"`
	AtRisk     []plan.Goal       `json:"at_risk"`
	InProgress []store.Issue     `json:"in_progress"`
	Waiting    []store.Issue     `json:"waiting"`
	Ready      []store.Issue     `json:"ready"`
	Blocked    []store.Issue     `json:"blocked"`
	Questions  []store.Question  `json:"open_questions"`
	Sessions   []store.Session   `json:"live_sessions"`
	// Holds maps each actor holding in-progress work, live session or not, to the ids it holds.
	Holds map[string][]string `json:"holds"`
	// Checkouts lists the sibling checkouts that are held or reserved, without branch or dirty state.
	Checkouts []checkout.Row `json:"checkouts,omitempty"`
	// PRs is what each open pull request needs next; nil when unknown.
	PRs *pulls.Board `json:"prs,omitempty"`
	// Split is this week's spent and planned time, goals against maintenance.
	Split     plan.Split      `json:"week_split"`
	Followups []store.Issue   `json:"followups_due"`
	Deferred  []plan.Deferral `json:"deferred"`
}

// ReleasedIssues answers the issues whose claims were just released.
func (r *Report) ReleasedIssues() []store.Issue { return r.issuesIn(r.Released) }

// MergedIssues answers the issues closed because their PRs merged.
func (r *Report) MergedIssues() []store.Issue { return r.issuesIn(r.Merged) }

// WokenIssues answers the deferred issues reopened because a trigger fired.
func (r *Report) WokenIssues() []store.Issue { return r.issuesIn(r.Woken) }

// DeferredIssues answers the deferred issues without their triggers.
func (r *Report) DeferredIssues() []store.Issue {
	out := make([]store.Issue, 0, len(r.Deferred))
	for k := range r.Deferred {
		out = append(out, r.Deferred[k].Issue)
	}

	return out
}

func (r *Report) issuesIn(ids map[string]string) []store.Issue {
	var out []store.Issue

	for k := range r.Graph.Issues {
		if _, ok := ids[r.Graph.Issues[k].ID]; ok {
			out = append(out, r.Graph.Issues[k])
		}
	}

	return out
}
