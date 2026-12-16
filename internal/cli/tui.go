package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/project"
	"github.com/kyleking/taime-keeper/internal/report"
	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/tui"
)

// timelineEvents is how many of the newest status events the timeline reads.
const timelineEvents = 100_000

var errReconcile = errors.New("reconcile")

// Source is one project's plan as the TUI reads and answers it.
type Source struct{ a *app }

var _ tui.Source = Source{}

// NewSource answers the plan of proj in st as the TUI reads it. Offline skips every GitHub query.
func NewSource(st *store.Store, proj project.Context, actor string, offline bool) Source {
	return Source{a: &app{
		env: Env{Stderr: io.Discard, Getenv: func(string) string { return "" }},
		st:  st, proj: proj, actor: actor, offline: offline,
	}}
}

// Load reads the plan, the history the timeline draws, the last day's sessions, and the newest events.
func (s Source) Load(ctx context.Context) (tui.Snapshot, error) {
	r, err := s.a.buildReport(ctx, 0, nil)
	if err != nil {
		return tui.Snapshot{}, err
	}

	events, err := s.a.st.Events(ctx, store.EventFilter{
		Project: s.a.proj.Key, Kinds: []string{"claimed", "status", "closed", "reopened"}, Limit: timelineEvents,
	})
	if err != nil {
		return tui.Snapshot{}, fmt.Errorf("reading history: %w", err)
	}

	sessions, err := s.a.st.Sessions(ctx, s.a.proj.Key, r.Generated.Add(-tui.SessionWindow))
	if err != nil {
		return tui.Snapshot{}, err //nolint:wrapcheck // store errors carry context
	}

	log, err := s.a.st.Events(ctx, store.EventFilter{Project: s.a.proj.Key, Limit: tui.LogEvents})
	if err != nil {
		return tui.Snapshot{}, fmt.Errorf("reading the log: %w", err)
	}

	detail, err := s.detail(ctx, r)
	if err != nil {
		return tui.Snapshot{}, err
	}

	return tui.Snapshot{Report: r, Events: events, Sessions: sessions, Log: log, Detail: detail}, nil
}

// detail loads the issues the TUI shows links and comments for.
func (s Source) detail(ctx context.Context, r *report.Report) (map[string]store.Issue, error) {
	out := map[string]store.Issue{}

	for _, id := range tui.DetailIDs(r) {
		i, err := s.a.st.GetIssue(ctx, id)
		if err != nil {
			return nil, err //nolint:wrapcheck // store errors carry context
		}

		out[id] = i
	}

	return out, nil
}

// Reconcile does what tk status does before it reads: close merged work, wake deferred issues, release stale claims.
func (s Source) Reconcile(ctx context.Context) error {
	var warnings strings.Builder

	a := *s.a
	a.env.Stderr = &warnings

	a.reconcile(ctx, true)

	if _, err := a.releaseStaleClaims(ctx); err != nil {
		return err
	}

	if w := strings.TrimSpace(strings.ReplaceAll(warnings.String(), "tk: ", "")); w != "" {
		return fmt.Errorf("%w: %s", errReconcile, w)
	}

	return nil
}

// Answer records the answer as the user of this tk.
func (s Source) Answer(ctx context.Context, questionID int64, text string) error {
	if _, err := s.a.st.Answer(ctx, s.a.actor, questionID, text); err != nil {
		return fmt.Errorf("recording the answer: %w", err)
	}

	return nil
}

// runTUI opens the TUI on this project's plan.
func runTUI(ctx context.Context, env Env) error {
	a, err := newApp(ctx, env)
	if err != nil {
		return err
	}
	defer a.st.Close() //nolint:errcheck // nothing useful to do on close failure at exit

	a.env.Stderr = io.Discard
	a.actor = humanActor(a.env.Getenv)

	local := time.Local //nolint:gosmopolitan // times are drawn for the local user

	return tui.Run(ctx, Source{a: a}, tui.Options{Location: local}) //nolint:wrapcheck // Run names what failed
}
