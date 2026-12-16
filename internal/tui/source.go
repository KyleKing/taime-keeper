// Package tui is the terminal reader for a tk plan: an inbox of what needs
// the human and a goal view with a timeline.
package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/kyleking/aragonite/tui/coach"

	"github.com/kyleking/taime-keeper/internal/report"
	"github.com/kyleking/taime-keeper/internal/store"
)

// Source is the plan as the TUI reads and answers it.
type Source interface {
	// Load reads the plan without writing to it.
	Load(ctx context.Context) (Snapshot, error)
	// Reconcile applies what changed outside tk (merged PRs, fired triggers) and may query GitHub.
	Reconcile(ctx context.Context) error
	// Answer records the answer to an open question and unparks the issue it parked.
	Answer(ctx context.Context, questionID int64, text string) error
}

// Snapshot is one read of the plan.
type Snapshot struct {
	Report *report.Report
	// Events are the claimed, status, closed, and reopened transitions the timeline draws.
	Events []store.Event
	// Detail holds the issues DetailIDs names with their links and comments loaded, by id.
	Detail map[string]store.Issue
	// Sessions are the sessions seen within SessionWindow, most recently seen first.
	Sessions []store.Session
	// Log is the newest LogEvents events of every kind, oldest first.
	Log []store.Event
}

const (
	// SessionWindow is how far back the Sessions tab and the Log histogram look.
	SessionWindow = 24 * time.Hour
	// LogEvents is how many of the newest events the Log tab reads.
	LogEvents = 2000
)

// Ticker schedules fn after d, as tea.Tick does.
type Ticker func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd

// Options are what the caller decides about one run.
type Options struct {
	// Location is the zone times are drawn in. Nil draws UTC.
	Location *time.Location
	// Ticker replaces tea.Tick for the refresh timer, so a test never waits.
	Ticker Ticker
	// Ledger remembers whether the welcome card was shown. Nil never shows it.
	Ledger *coach.Ledger
	// Refresh is the time between reloads. Zero is DefaultRefresh.
	Refresh time.Duration
}

// DefaultRefresh is how often the plan reloads.
const DefaultRefresh = 5 * time.Second
