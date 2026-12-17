package gantt_test

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kyleking/aragonite/hermetic"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/tui/gantt"
)

var update = flag.Bool("update", false, "rewrite golden files")

var now = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func TestMain(m *testing.M) {
	time.Local = time.UTC //nolint:gosmopolitan // due days are local days, so the fixture pins the zone

	flag.Parse()
	hermetic.Main(m, hermetic.App("taime-keeper"), hermetic.Shared("tk.db*"))
}

func at(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC)
}

type issueOpt func(*store.Issue)

func est(active, wait int) issueOpt {
	return func(i *store.Issue) {
		if active > 0 {
			i.EstActiveMin = &active
		}

		if wait > 0 {
			i.EstWaitMin = &wait
		}
	}
}

func due(day string) issueOpt { return func(i *store.Issue) { i.Due = day } }

func spent(active, wait time.Duration, since time.Time) issueOpt {
	return func(i *store.Issue) {
		i.ActiveSec, i.WaitSec, i.StateSince = int64(active.Seconds()), int64(wait.Seconds()), since
	}
}

func mk(id, title string, typ store.Type, st store.Status, opts ...issueOpt) store.Issue {
	i := store.Issue{ID: id, Title: title, Type: typ, Status: st, CreatedAt: at(10, 9, 0), StateSince: at(10, 9, 0)}
	for _, o := range opts {
		o(&i)
	}

	return i
}

func event(id, kind string, ts time.Time, to store.Status) store.Event {
	return store.Event{IssueID: id, Kind: kind, TS: ts, NewValue: string(to)}
}

func child(c, p string) store.Dep {
	return store.Dep{IssueID: c, DependsOnID: p, Type: store.DepParentChild}
}

func blocks(a, b string) store.Dep {
	return store.Dep{IssueID: a, DependsOnID: b, Type: store.DepBlocks}
}

// fixture is three goals: "Ship v1" is late and holds a closed issue that beat its
// estimate, a waiting one, an overrun one, a blocked parent with checkpoints, and one with no estimate.
func fixture() gantt.Input {
	const (
		ms   = store.TypeMilestone
		goal = store.TypeGoal
	)

	issues := []store.Issue{
		mk("m1", "Ship v1", ms, store.StatusOpen, due("2026-12-15")),
		mk("a", "SQLite store", goal, store.StatusClosed, est(480, 0), spent(6*time.Hour, 0, at(14, 15, 0))),
		mk("b", "CLI commands", goal, store.StatusWaiting, est(180, 120),
			spent(150*time.Minute, 0, at(16, 10, 30))),
		mk("c", "Parser", goal, store.StatusInProgress, est(60, 0), spent(0, 0, at(16, 6, 0))),
		mk("d", "Export", goal, store.StatusOpen, est(180, 0)),
		mk("d1", "Export JSON", store.TypeCheckpoint, store.StatusOpen, est(90, 0)),
		mk("d2", "Export CSV", store.TypeCheckpoint, store.StatusOpen, est(90, 0)),
		mk("e", "Docs", goal, store.StatusOpen),
		mk("m2", "Release notes", ms, store.StatusOpen, due("2026-12-18")),
		mk("f", "Draft notes", goal, store.StatusOpen, est(120, 0)),
		mk("g", "Review notes", goal, store.StatusOpen, est(60, 0)),
		mk("m3", "TUI", ms, store.StatusOpen),
		mk("h", "Timeline view", goal, store.StatusOpen, est(600, 0)),
		mk("i", "Goals tab", goal, store.StatusOpen, est(300, 0)),
	}

	deps := []store.Dep{
		child("a", "m1"), child("b", "m1"), child("c", "m1"), child("d", "m1"), child("e", "m1"),
		child("d1", "d"), child("d2", "d"),
		child("f", "m2"), child("g", "m2"), child("h", "m3"), child("i", "m3"),
		blocks("d", "c"), blocks("e", "b"), blocks("i", "h"),
	}

	events := []store.Event{
		event("a", "claimed", at(14, 9, 0), store.StatusInProgress),
		event("a", "closed", at(14, 15, 0), store.StatusClosed),
		event("b", "claimed", at(16, 8, 0), store.StatusInProgress),
		event("b", "status", at(16, 10, 30), store.StatusWaiting),
		event("c", "claimed", at(16, 6, 0), store.StatusInProgress),
	}

	g := plan.NewGraph(issues, deps)

	return gantt.Input{Graph: g, Forecast: g.Forecast(now, 2), Events: events, Now: now}
}

func TestGolden(t *testing.T) {
	t.Parallel()

	in := fixture()

	for _, tc := range []struct {
		name     string
		selected string
	}{
		{name: "overview"},
		{name: "selected", selected: "m1"},
	} {
		for _, width := range []int{60, 100, 160} {
			t.Run(fmt.Sprintf("%s_%d", tc.name, width), func(t *testing.T) {
				t.Parallel()

				chart := gantt.Overview(in)
				if tc.selected != "" {
					chart = gantt.Selected(in, tc.selected)
				}

				opts := gantt.Options{Width: width, Now: now, Summary: chart.Summary, Focus: chart.Focus}
				lines := gantt.Render(chart.Rows, opts)
				got := renderText(lines)

				for n, l := range lines {
					if w := gantt.TextWidth(l.Text()); w != width {
						t.Errorf("line %d is %d cells, want %d: %q", n, w, width, l.Text())
					}
				}

				golden(t, filepath.Join("testdata", fmt.Sprintf("%s_%d.golden", tc.name, width)), got)
			})
		}
	}
}

func TestRenderFitsEveryWidth(t *testing.T) {
	t.Parallel()

	rows := gantt.Selected(fixture(), "m1").Rows
	rows = append(rows,
		gantt.Row{Label: "\u65e5\u672c\u8a9e\u306e\u9577\u3044 with a long tail that must be cut", Depth: 3},
		gantt.Row{Label: "tab\tand\nnewline"},
	)
	summary := "a summary that is longer than most widths"

	for _, width := range []int{0, 8, 20, 37, 60, 99, 160, 211} {
		for n, l := range gantt.Render(rows, gantt.Options{Width: width, Now: now, Summary: summary}) {
			if w := gantt.TextWidth(l.Text()); w != width {
				t.Errorf("width %d line %d is %d cells: %q", width, n, w, l.Text())
			}
		}
	}
}

func TestExplicitWindowScrollsAndZooms(t *testing.T) {
	t.Parallel()

	chart := gantt.Selected(fixture(), "m1")
	opts := gantt.Options{Width: 100, Now: now, From: at(16, 0, 0), To: at(17, 0, 0)}
	got := renderText(gantt.Render(chart.Rows, opts))

	golden(t, filepath.Join("testdata", "zoomed_day_100.golden"), got)
}

func renderText(lines []gantt.Line) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.Text())
		b.WriteByte('\n')
	}

	return b.String()
}

func golden(t *testing.T, path, got string) {
	t.Helper()

	if *update {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(path) //nolint:gosec // paths are fixed test names
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}

	if string(want) != got {
		t.Errorf("%s differs (run with -update and review):\n--- got\n%s--- want\n%s", path, got, want)
	}
}
