package tui

import (
	"context"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"
	"github.com/kyleking/aragonite/tui/coach"
	"github.com/kyleking/aragonite/tui/launch"
	"github.com/kyleking/aragonite/tui/resume"
	"github.com/kyleking/aragonite/tui/theme"
)

// appName names tk's state under $XDG_STATE_HOME.
const appName = "taime-keeper"

// Run draws the TUI on the terminal until the user quits.
func Run(ctx context.Context, src Source, opts Options) error {
	km, err := DefaultKeymap()
	if err != nil {
		return err
	}

	if opts.Ledger == nil {
		opts.Ledger = openLedger()
	}

	profile := theme.Profile(os.Stdout, os.Environ())
	build := func(dark bool) tea.Model {
		return New(ctx, src, km, Appearance{Dark: dark, Profile: profile}, opts)
	}

	var app tea.Model = launch.New(build)
	if theme.Pinned() {
		app = build(true)
	}

	program := tea.NewProgram(app, tea.WithContext(ctx), tea.WithColorProfile(profile))
	stop := resume.Watch(program)

	defer stop()

	if _, err := program.Run(); err != nil {
		return fmt.Errorf("tk exited: %w", err)
	}

	return nil
}

// openLedger is the coach's ledger. One that cannot be opened is nil, which never shows the welcome card.
func openLedger() *coach.Ledger {
	l, err := coach.OpenLedger(appName)
	if err != nil {
		return nil
	}

	return l
}
