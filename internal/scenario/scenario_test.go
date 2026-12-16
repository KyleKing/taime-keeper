package scenario_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/scenario"
	"github.com/kyleking/taime-keeper/internal/store"
)

var now = time.Date(2026, 12, 16, 14, 30, 0, 0, time.UTC)

const liveWindow = 30 * time.Minute

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "tk-scenario-test-")
	if err != nil {
		panic(err)
	}

	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "TK_DB", "TK_PROJECT", "TK_ACTOR"} {
		if err := os.Unsetenv(k); err != nil {
			panic(err)
		}
	}

	for k, v := range map[string]string{
		"HOME": root, "XDG_DATA_HOME": root + "/data", "XDG_CONFIG_HOME": root + "/config",
		"GIT_CONFIG_GLOBAL": root + "/gitconfig", "GIT_CONFIG_NOSYSTEM": "1",
	} {
		if err := os.Setenv(k, v); err != nil {
			panic(err)
		}
	}

	code := m.Run()

	if err := os.RemoveAll(root); err != nil && code == 0 {
		code = 1
	}

	os.Exit(code)
}

// view is a seeded scenario read the way the TUI reads it.
type view struct {
	graph     *plan.Graph
	forecast  *plan.Forecast
	issues    []store.Issue
	goals     []plan.Goal
	atRisk    []plan.Goal
	open      []store.Question
	answered  []store.Question
	live      []store.Session
	events    []store.Event
	calibrate plan.Calibration
}

func seed(t *testing.T, name string) *view {
	t.Helper()

	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tk.db")

	if err := scenario.Seed(ctx, path, name, now); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(ctx, path, store.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})

	p := scenario.ProjectKey
	v := &view{}

	if v.issues, err = st.ListIssues(ctx, store.Filter{Project: p}); err != nil {
		t.Fatal(err)
	}

	for k := range v.issues {
		full, err := st.GetIssue(ctx, v.issues[k].ID)
		if err != nil {
			t.Fatal(err)
		}

		v.issues[k] = full
	}

	deps, err := st.Deps(ctx, p)
	if err != nil {
		t.Fatal(err)
	}

	all, err := st.Questions(ctx, store.QuestionFilter{Project: p})
	if err != nil {
		t.Fatal(err)
	}

	for k := range all {
		if all[k].AnsweredAt == nil {
			v.open = append(v.open, all[k])
		} else {
			v.answered = append(v.answered, all[k])
		}
	}

	sessions, err := st.Sessions(ctx, p, now.Add(-liveWindow))
	if err != nil {
		t.Fatal(err)
	}

	for k := range sessions {
		if sessions[k].EndedAt == nil {
			v.live = append(v.live, sessions[k])
		}
	}

	if v.events, err = st.Events(ctx, store.EventFilter{Project: p, Limit: 100_000}); err != nil {
		t.Fatal(err)
	}

	v.graph = plan.NewGraph(v.issues, deps)
	v.forecast = v.graph.Forecast(now, max(1, len(v.live)))
	v.goals, v.atRisk = v.graph.Goals(v.forecast), v.graph.AtRisk(v.forecast)
	v.calibrate = v.forecast.Calibration

	return v
}

func (v *view) count(pred func(*store.Issue) bool) int {
	n := 0

	for k := range v.issues {
		if pred(&v.issues[k]) {
			n++
		}
	}

	return n
}

func (v *view) status(s store.Status) int {
	return v.count(func(i *store.Issue) bool { return i.Status == s })
}

func (v *view) risks() map[plan.Risk]int {
	out := map[plan.Risk]int{}
	for k := range v.atRisk {
		out[v.atRisk[k].Risk]++
	}

	return out
}

func (v *view) waitKinds() []string {
	var kinds []string

	for k := range v.issues {
		if i := &v.issues[k]; i.Status == store.StatusWaiting && !slices.Contains(kinds, i.WaitOn) {
			kinds = append(kinds, i.WaitOn)
		}
	}

	return kinds
}

func (v *view) maxDepth() int {
	depth := 0
	for k := range v.goals {
		depth = max(depth, v.goals[k].Depth)
	}

	return depth
}

func (v *view) closedLeaves() int {
	return v.count(func(i *store.Issue) bool { return i.Status == store.StatusClosed && v.graph.Leaf(i) })
}

func (v *view) maxTitle() int {
	n := 0
	for k := range v.issues {
		n = max(n, utf8.RuneCountInString(v.issues[k].Title))
	}

	return n
}

func expectf(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()

	if !ok {
		t.Errorf(format, args...)
	}
}

var checks = map[string]func(*testing.T, *view){
	"busy": func(t *testing.T, v *view) {
		t.Helper()
		expectf(t, len(v.issues) >= 25, "want 25+ issues, got %d", len(v.issues))
		expectf(t, len(v.open) >= 2 && len(v.answered) >= 1, "questions: %d open, %d answered", len(v.open),
			len(v.answered))
		expectf(t, v.risks()[plan.AtRisk] >= 1, "want an at-risk goal, got %v", v.risks())
		expectf(t, len(v.live) >= 3, "want 3+ live sessions, got %d", len(v.live))
		expectf(t, v.calibrate.ActiveN >= plan.MinSamples && v.calibrate.WaitN >= plan.MinSamples,
			"want calibration samples, got %d active and %d wait", v.calibrate.ActiveN, v.calibrate.WaitN)
		expectf(t, v.closedLeaves() >= 6, "want 6+ closed leaves, got %d", v.closedLeaves())
		expectf(t, v.maxDepth() >= 1, "want a nested milestone")
		expectf(t, len(v.graph.FollowupsDue()) >= 1, "want a fired follow-up")
		expectf(t, len(v.graph.BlockedIssues()) >= 3, "want a blocked chain, got %d", len(v.graph.BlockedIssues()))

		for _, kind := range []string{"review", "ci", store.WaitHuman, "external"} {
			expectf(t, slices.Contains(v.waitKinds(), kind), "no issue waiting on %s", kind)
		}

		for _, typ := range store.Types {
			expectf(t, v.count(func(i *store.Issue) bool { return i.Type == typ }) > 0, "no %s issue", typ)
		}

		for _, st := range store.Statuses {
			expectf(t, v.status(st) > 0, "no %s issue", st)
		}

		var timed, onIssue bool

		for _, d := range v.graph.Deferred() {
			timed = timed || d.Trigger != nil && !d.Trigger.At.IsZero()
			onIssue = onIssue || d.Trigger != nil && d.Trigger.Issue != ""
		}

		expectf(t, timed && onIssue, "want a timed and a tk-issue trigger, got timed=%v issue=%v", timed, onIssue)

		handoffs := v.count(func(i *store.Issue) bool { return i.Handoff != nil })
		expectf(t, handoffs >= 2, "want 2+ handoffs, got %d", handoffs)
		expectf(t,
			v.count(func(i *store.Issue) bool { return len(i.Links) > 0 && i.Status == store.StatusWaiting }) >= 2,
			"want waiting issues with PR links")
	},
	"cold-start": func(t *testing.T, v *view) {
		t.Helper()
		expectf(t, v.status(store.StatusClosed) == 0 && v.calibrate.ActiveN == 0, "cold start has history")
		expectf(t, len(v.live) == 1, "want 1 live session, got %d", len(v.live))
		expectf(t, len(v.goals) == 1 && v.goals[0].Issue.Due != "", "want one dated milestone")
		expectf(t, v.count(func(i *store.Issue) bool { return i.Estimated() }) >= 5, "want 5 estimated issues")
	},
	"empty": func(t *testing.T, v *view) {
		t.Helper()
		expectf(t, len(v.issues) == 0 && len(v.events) == 0, "empty has %d issues and %d events", len(v.issues),
			len(v.events))
	},
	"inbox": func(t *testing.T, v *view) {
		t.Helper()
		expectf(t, len(v.open) >= 8, "want 8+ open questions, got %d", len(v.open))
		expectf(t, slices.ContainsFunc(v.open, func(q store.Question) bool {
			return strings.Count(q.Question,
				"\n\n") >= 2
		}),
			"want a multi-paragraph question")
		expectf(t,
			v.count(func(i *store.Issue) bool {
				return i.Status == store.StatusWaiting && i.WaitOn == store.WaitHuman
			}) >= 3,
			"want issues waiting on a human")
		expectf(t, len(v.graph.FollowupsDue()) >= 2, "want 2+ fired follow-ups")
		expectf(t, len(v.answered) >= 1, "want an answered question")
	},
	"late": func(t *testing.T, v *view) {
		t.Helper()

		for _, r := range []plan.Risk{plan.Late, plan.AtRisk, plan.Unplanned} {
			expectf(t, v.risks()[r] >= 1, "no %q goal, got %v", r, v.risks())
		}
	},
	"long": func(t *testing.T, v *view) {
		t.Helper()
		expectf(t, len(v.issues) >= 60, "want 60+ issues, got %d", len(v.issues))
		expectf(t, v.maxDepth() >= 5, "want a milestone tree 6 deep, got depth %d", v.maxDepth())
		expectf(t, v.maxTitle() >= 150, "want a 150+ character title, got %d", v.maxTitle())
		expectf(t, v.count(func(i *store.Issue) bool {
			return strings.ContainsFunc(i.Title, func(r rune) bool { return r >= 0x3000 })
		}) > 0,
			"want wide glyphs in titles")
		expectf(t, slices.ContainsFunc(v.live, func(s store.Session) bool { return len(s.Worktree) > 100 }),
			"want a long worktree name")
		expectf(t, v.calibrate.ActiveN >= plan.MinSamples, "want calibration samples")
	},
}

func TestScenarios(t *testing.T) {
	t.Parallel()

	for _, sc := range scenario.All() {
		check, ok := checks[sc.Name]
		if !ok {
			t.Fatalf("scenario %q has no checks", sc.Name)
		}

		t.Run(sc.Name, func(t *testing.T) {
			t.Parallel()

			v := seed(t, sc.Name)
			check(t, v)

			var last time.Time

			for _, e := range v.events {
				expectf(t, !e.TS.Before(last), "event %d (%s) at %s precedes the one before it", e.ID, e.Kind, e.TS)
				expectf(t, !e.TS.After(now), "event %d (%s) at %s is after now", e.ID, e.Kind, e.TS)

				last = e.TS
			}

			for k := range v.issues {
				i := &v.issues[k]
				if i.Status != store.StatusInProgress {
					continue
				}

				expectf(t, slices.ContainsFunc(v.live, func(s store.Session) bool { return s.ID == i.Assignee }),
					"%s is held by %q, which is not a live session", i.ID, i.Assignee)
			}

			again := seed(t, sc.Name)

			ids := func(v *view) []string {
				out := make([]string, 0, len(v.issues))
				for k := range v.issues {
					out = append(out, v.issues[k].ID+" "+v.issues[k].Title)
				}

				return out
			}

			expectf(t, slices.Equal(ids(v), ids(again)), "seeding twice gave different issues")
			expectf(t, reflect.DeepEqual(v.events, again.events), "seeding twice gave different events")
		})
	}
}
