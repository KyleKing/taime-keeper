package plan_test

import (
	"math"
	"testing"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func issue(id string, st store.Status, est int) store.Issue {
	i := store.Issue{ID: id, Title: id, Status: st, Type: store.TypeGoal, StateSince: now, CreatedAt: now}
	if est > 0 {
		i.EstActiveMin = new(est)
	}

	return i
}

func blocks(a, b string) store.Dep {
	return store.Dep{IssueID: a, DependsOnID: b, Type: store.DepBlocks}
}

func child(c, p string) store.Dep {
	return store.Dep{IssueID: c, DependsOnID: p, Type: store.DepParentChild}
}

func ids(issues []store.Issue) []string {
	out := make([]string, 0, len(issues))
	for k := range issues {
		out = append(out, issues[k].ID)
	}

	return out
}

func TestReadyAndBlocked(t *testing.T) {
	t.Parallel()

	m := issue("m", store.StatusOpen, 0)
	m.Type = store.TypeMilestone
	pre := issue("pre", store.StatusOpen, 10)
	g := issue("g", store.StatusOpen, 10)
	cp := issue("cp", store.StatusOpen, 10)
	done := issue("done", store.StatusClosed, 10)
	after := issue("after", store.StatusOpen, 10)
	wait := issue("wait", store.StatusWaiting, 10)

	gr := plan.NewGraph(
		[]store.Issue{m, pre, g, cp, done, after, wait},
		[]store.Dep{blocks("m", "pre"), child("g", "m"), child("cp", "g"), blocks("after", "done")},
	)

	// m is a milestone; g has an open child; cp inherits m's blocker; wait is not open.
	if got := ids(gr.Ready()); len(got) != 2 || got[0] != "pre" || got[1] != "after" {
		t.Errorf("ready = %v, want [pre after]", got)
	}

	if !gr.Blocked("cp") || gr.Blocked("after") {
		t.Error("blocking through the parent chain is wrong")
	}

	if got := len(gr.BlockedIssues()); got != 3 {
		t.Errorf("blocked count %d, want 3 (m, g, cp)", got)
	}

	if got := len(gr.Descendants("m")); got != 2 {
		t.Errorf("descendants %d", got)
	}
}

func TestForecastCriticalPathAndSlots(t *testing.T) {
	t.Parallel()

	a := issue("a", store.StatusOpen, 60)
	b := issue("b", store.StatusOpen, 30)
	b.EstWaitMin = new(120)
	c := issue("c", store.StatusOpen, 45)
	gr := plan.NewGraph([]store.Issue{a, b, c}, []store.Dep{blocks("b", "a")})

	f := gr.Forecast(now, 1)
	if f.ActiveMin != 135 || f.WaitMin != 120 {
		t.Errorf("active %.0f wait %.0f", f.ActiveMin, f.WaitMin)
	}

	if f.CriticalMin != 210 || len(f.CriticalPath) != 2 || f.CriticalPath[0] != "a" {
		t.Errorf("critical %.0f %v, want 210 [a b]", f.CriticalMin, f.CriticalPath)
	}

	if f.ParallelMin != 210 {
		t.Errorf("1 slot projection %.0f, want max(210, 135)", f.ParallelMin)
	}

	if !f.ETA.Equal(now.Add(210 * time.Minute)) {
		t.Errorf("eta %v", f.ETA)
	}
}

func TestForecastSubtractsElapsedAndFills(t *testing.T) {
	t.Parallel()

	run := issue("run", store.StatusInProgress, 60)
	run.StateSince = now.Add(-90 * time.Minute)
	blank := issue("blank", store.StatusOpen, 0)
	gr := plan.NewGraph([]store.Issue{run, blank, issue("e", store.StatusOpen, 20)}, nil)

	f := gr.Forecast(now, 2)
	if r := f.Remaining["run"]; r.Active != 0 || !r.Overrun {
		t.Errorf("overrun issue remaining %+v", r)
	}

	if r := f.Remaining["blank"]; !r.Filled || r.Active != 40 {
		t.Errorf("unestimated issue %+v, want filled with median 40", r)
	}

	if f.Unestimated != 1 || f.Open != 3 {
		t.Errorf("open %d unestimated %d", f.Open, f.Unestimated)
	}
}

func TestCalibration(t *testing.T) {
	t.Parallel()

	actuals := []int64{20, 40, 60}
	issues := make([]store.Issue, 0, len(actuals))

	for k, actual := range actuals { // estimates 10 each -> ratios 2,4,6 -> median 4
		i := issue(string(rune('a'+k)), store.StatusClosed, 10)
		i.ActiveSec = actual * 60
		issues = append(issues, i)
	}

	open := issue("open", store.StatusOpen, 10)
	gr := plan.NewGraph(append(issues, open), nil)

	c := gr.Calibrate(now)
	if c.ActiveN != 3 || c.ActiveFactor != 4 || c.WaitFactor != 1 {
		t.Errorf("calibration %+v", c)
	}

	if f := gr.Forecast(now, 1); f.ActiveMin != 40 {
		t.Errorf("calibrated remaining %.0f, want 40", f.ActiveMin)
	}

	sims := gr.Similar(&open, gr.Issues, 2, now)
	if len(sims) != 2 || sims[0].ActualActive == 0 {
		t.Errorf("similar %+v", sims)
	}
}

func TestProgress(t *testing.T) {
	t.Parallel()

	m := issue("m", store.StatusOpen, 0)
	m.Type = store.TypeMilestone
	gr := plan.NewGraph(
		[]store.Issue{m, issue("x", store.StatusClosed, 30), issue("y", store.StatusOpen, 90)},
		[]store.Dep{child("x", "m"), child("y", "m")},
	)
	p := gr.Progress("m", gr.Forecast(now, 1))

	if p.Leaves != 2 || p.Closed != 1 || p.DoneMin != 30 || p.TotalMin != 120 || p.FinishInMin != 90 {
		t.Errorf("progress %+v", p)
	}
}

func TestParseAndFormatMinutes(t *testing.T) {
	t.Parallel()

	cases := map[string]int{"45": 45, "45m": 45, "1h30m": 90, "1.5h": 90, "2d": 2880, "1d2h": 1560}
	for in, want := range cases {
		if got, err := plan.ParseMinutes(in); err != nil || got != want {
			t.Errorf("ParseMinutes(%q) = %d, %v; want %d", in, got, err, want)
		}
	}

	for _, bad := range []string{"", "x", "1dx", "-5m"} {
		if _, err := plan.ParseMinutes(bad); err == nil {
			t.Errorf("ParseMinutes(%q) accepted", bad)
		}
	}

	formats := map[int]string{5: "5m", 125: "2h05m", 1500: "1d01h", -5: "-5m"}
	for in, want := range formats {
		if got := plan.FormatMinutes(in); got != want {
			t.Errorf("FormatMinutes(%d) = %q, want %q", in, got, want)
		}
	}

	if plan.Minutes(89) != 1 || math.Abs(float64(plan.Minutes(3600))-60) > 0 {
		t.Error("Minutes rounding")
	}
}

func TestCalibrationPerTypeAndWaitKind(t *testing.T) {
	t.Parallel()

	closed := func(id string, typ store.Type, estActive, actualActive int64, on string,
		estWait, actualWait int64,
	) store.Issue {
		i := issue(id, store.StatusClosed, int(estActive))
		i.Type, i.ActiveSec, i.WaitOn, i.WaitSec = typ, actualActive*60, on, actualWait*60
		if estWait > 0 {
			i.EstWaitMin = new(int(estWait))
		}

		return i
	}

	issues := make([]store.Issue, 0, 8)
	issues = append(issues,
		closed("b1", store.TypeBug, 10, 20, "review", 60, 30),
		closed("b2", store.TypeBug, 10, 20, "review", 60, 30),
		closed("b3", store.TypeBug, 10, 20, "review", 0, 30),
		closed("g1", store.TypeGoal, 10, 40, "", 0, 0),
		closed("never-started", store.TypeGoal, 10, 0, "", 120, 0),
		closed("r3", store.TypeChore, 0, 0, "review", 60, 30),
	)

	onReview := issue("on-review", store.StatusWaiting, 0)
	onReview.WaitOn, onReview.EstWaitMin = "review", new(60)
	onCI := issue("on-ci", store.StatusWaiting, 0)
	onCI.WaitOn = "ci"

	gr := plan.NewGraph(append(issues, onReview, onCI), nil)
	c := gr.Calibrate(now)

	if c.WaitN != 3 || c.Wait("review") != 0.5 || c.Wait("human") != 0.5 {
		t.Errorf("wait calibration %+v, want review x0.5 from 3 samples and the never-started issue left out", c)
	}

	if c.Active(store.TypeBug) != 2 || c.Active(store.TypeGoal) != 2 || c.ActiveByType[store.TypeGoal].N != 1 {
		t.Errorf("active by type %+v, want bug x2 and goal falling back to pooled x2", c.ActiveByType)
	}

	if c.Typical("review") != 30 || c.Typical("ci") != 7 || !c.TypicalWait["ci"].Seeded {
		t.Errorf("typical waits %+v, want review 30m measured and ci 7m seeded", c.TypicalWait)
	}

	f := gr.Forecast(now, 1)
	if f.Remaining["on-review"].Wait != 30 || f.Remaining["on-ci"].Wait != 7 {
		t.Errorf("remaining waits review %.0f ci %.0f, want 30 and 7", f.Remaining["on-review"].Wait,
			f.Remaining["on-ci"].Wait)
	}
}
