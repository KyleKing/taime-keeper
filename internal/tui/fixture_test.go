package tui_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/kyleking/taime-keeper/internal/cli"
	"github.com/kyleking/taime-keeper/internal/project"
	"github.com/kyleking/taime-keeper/internal/scenario"
	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/tui"
	"github.com/kyleking/taime-keeper/internal/tui/tuitest"
)

// fixedNow is a Monday noon, so a scenario's relative times land on the same days in every run.
var fixedNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

type fixture struct {
	st    *store.Store
	src   tui.Source
	model tea.Model
	// fire delivers the refresh timer's message, as if refresh had passed.
	fire func() tea.Msg
}

// open seeds scenario name at fixedNow into a database of its own and builds the model over it.
func open(t *testing.T, name string) *fixture {
	t.Helper()

	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tk.db")

	if err := scenario.Seed(ctx, path, name, fixedNow); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(ctx, path, store.WithClock(func() time.Time { return fixedNow }))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})

	km, err := tui.DefaultKeymap()
	if err != nil {
		t.Fatal(err)
	}

	f := &fixture{st: st}
	ticker := func(_ time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		f.fire = func() tea.Msg { return fn(fixedNow) }

		return nil
	}

	proj := project.Context{Key: scenario.ProjectKey, Prefix: scenario.ProjectPrefix}
	src := cli.NewSource(st, proj, "user:kyle", true)
	f.src = src
	f.model = tui.New(ctx, src, km, tui.Appearance{Dark: true, Profile: colorprofile.TrueColor},
		tui.Options{Ticker: ticker})

	return f
}

// run sizes the model, loads the plan, and sends each key, answering the commands they start.
func (f *fixture) run(t *testing.T, width, height int, keys ...string) string {
	t.Helper()

	f.model = tuitest.Drive(t, f.model, width, height, tuitest.Keys(keys...)...)

	return tuitest.Frame(f.model)
}
