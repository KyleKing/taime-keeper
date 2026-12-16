package store_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kyleking/taime-keeper/internal/store"
)

// clock is a settable test clock.
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newStore(t *testing.T) (*store.Store, *clock) {
	t.Helper()

	c := &clock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}

	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "tk.db"), store.WithClock(c.now))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	if _, err := s.EnsureProject(context.Background(), "p", "tp", false); err != nil {
		t.Fatal(err)
	}

	return s, c
}

func mustCreate(t *testing.T, s *store.Store, in store.NewIssue) store.Issue {
	t.Helper()

	in.Project = "p"

	i, err := s.CreateIssue(context.Background(), "agent", in)
	if err != nil {
		t.Fatal(err)
	}

	return i
}

func TestTimeAccounting(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, c := newStore(t)
	i := mustCreate(t, s, store.NewIssue{Title: "work", EstActiveMin: new(30)})

	steps := []struct {
		to      store.Status
		advance time.Duration
	}{
		{store.StatusInProgress, 20 * time.Minute},
		{store.StatusWaiting, 2 * time.Hour},
		{store.StatusInProgress, 10 * time.Minute},
		{store.StatusClosed, time.Hour},
	}

	for _, st := range steps {
		if _, err := s.SetStatus(ctx, "agent", i.ID, store.Transition{Status: st.to, WaitOn: "review"}); err != nil {
			t.Fatal(err)
		}

		c.advance(st.advance)
	}

	got, err := s.GetIssue(ctx, i.ID)
	if err != nil {
		t.Fatal(err)
	}

	if got.ActiveSec != 30*60 || got.WaitSec != 2*3600 {
		t.Errorf("active=%ds wait=%ds, want 1800s and 7200s", got.ActiveSec, got.WaitSec)
	}

	if a, w := got.Elapsed(c.now()); a != 30*60 || w != 2*3600 {
		t.Errorf("closed issue keeps accruing: %d %d", a, w)
	}

	if got.StartedAt == nil || got.ClosedAt == nil {
		t.Errorf("started_at/closed_at not set: %+v", got)
	}

	events, err := s.Events(ctx, store.EventFilter{IssueID: i.ID})
	if err != nil {
		t.Fatal(err)
	}

	kinds := ""
	var kindsSb99 strings.Builder
	for _, e := range events {
		kindsSb99.WriteString(e.Kind + " ")
	}
	kinds += kindsSb99.String()

	if want := "created estimated claimed status claimed closed "; kinds != want {
		t.Errorf("event kinds %q, want %q", kinds, want)
	}
}

func TestDepsRejectCycles(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, _ := newStore(t)
	a := mustCreate(t, s, store.NewIssue{Title: "a"})
	b := mustCreate(t, s, store.NewIssue{Title: "b", BlockedBy: []string{a.ID}})

	if err := s.AddDep(ctx, "x", a.ID, b.ID, store.DepBlocks); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("cycle accepted: %v", err)
	}

	if err := s.AddDep(ctx, "x", a.ID, a.ID, store.DepBlocks); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("self dependency accepted: %v", err)
	}

	if err := s.AddDep(ctx, "x", a.ID, b.ID, store.DepRelated); err != nil {
		t.Errorf("related edges may form cycles: %v", err)
	}

	if err := s.RemoveDep(ctx, "x", b.ID, a.ID); err != nil {
		t.Fatal(err)
	}

	if err := s.RemoveDep(ctx, "x", b.ID, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second remove: %v", err)
	}
}

func TestParentIsReplaced(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, _ := newStore(t)
	m1 := mustCreate(t, s, store.NewIssue{Title: "m1", Type: store.TypeMilestone})
	m2 := mustCreate(t, s, store.NewIssue{Title: "m2", Type: store.TypeMilestone})
	g := mustCreate(t, s, store.NewIssue{Title: "g", Parent: m1.ID})

	if err := s.AddDep(ctx, "x", g.ID, m2.ID, store.DepParentChild); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetIssue(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}

	if got.Parent != m2.ID || len(got.Deps) != 1 {
		t.Errorf("parent %q deps %v, want only %s", got.Parent, got.Deps, m2.ID)
	}
}

func TestResolveID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, _ := newStore(t)
	i := mustCreate(t, s, store.NewIssue{Title: "x"})

	for _, ref := range []string{i.ID, i.ID[len("tp-"):]} {
		got, err := s.ResolveID(ctx, "p", ref)
		if err != nil || got != i.ID {
			t.Errorf("ResolveID(%q) = %q, %v", ref, got, err)
		}
	}

	if _, err := s.ResolveID(ctx, "p", "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown ref: %v", err)
	}
}

func TestQuestionsParkAndRelease(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, _ := newStore(t)
	i := mustCreate(t, s, store.NewIssue{Title: "x"})

	q, err := s.Ask(ctx, "agent", "p", i.ID, "which?", true)
	if err != nil {
		t.Fatal(err)
	}

	got, _ := s.GetIssue(ctx, i.ID) //nolint:errcheck // checked through fields
	if got.Status != store.StatusWaiting || got.WaitOn != "human" {
		t.Fatalf("not parked: %s %s", got.Status, got.WaitOn)
	}

	open, _ := s.Questions(ctx, store.QuestionFilter{Project: "p", Open: true}) //nolint:errcheck // len checked
	if len(open) != 1 {
		t.Fatalf("open questions %d", len(open))
	}

	if _, err := s.Answer(ctx, "user:k", q.ID, "this one"); err != nil {
		t.Fatal(err)
	}

	got, _ = s.GetIssue(ctx, i.ID) //nolint:errcheck // checked through fields
	if got.Status != store.StatusOpen {
		t.Errorf("not released: %s", got.Status)
	}

	undelivered, _ := s.Questions(ctx, store.QuestionFilter{Undelivered: true}) //nolint:errcheck // len checked
	if len(undelivered) != 1 {
		t.Fatalf("undelivered %d", len(undelivered))
	}

	if err := s.MarkDelivered(ctx, []int64{q.ID}); err != nil {
		t.Fatal(err)
	}

	undelivered, _ = s.Questions(ctx, store.QuestionFilter{Undelivered: true}) //nolint:errcheck // len checked
	if len(undelivered) != 0 {
		t.Errorf("still undelivered: %d", len(undelivered))
	}

	if _, err := s.Answer(ctx, "u", 999, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown question: %v", err)
	}
}

func TestSessions(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, c := newStore(t)

	created, err := s.TouchSession(ctx, store.Session{ID: "s1", Project: "p", Worktree: "/w"})
	if err != nil || !created {
		t.Fatalf("first touch: %v %v", created, err)
	}

	if err := s.SessionPrompt(ctx, "s1"); err != nil {
		t.Fatal(err)
	}

	for range 3 {
		if err := s.SessionToolCall(ctx, "s1", false); err != nil {
			t.Fatal(err)
		}
	}

	c.advance(time.Minute)

	again := store.Session{ID: "s1", Project: "p"}
	if created, _ := s.TouchSession(ctx, again); created { //nolint:errcheck // flag checked
		t.Error("second touch created")
	}

	got, err := s.GetSession(ctx, "s1")
	if err != nil || got.ToolCalls != 3 || got.Worktree != "/w" || got.LastPromptAt == nil {
		t.Errorf("session %+v %v", got, err)
	}

	if err := s.EndSession(ctx, "s1"); err != nil {
		t.Fatal(err)
	}

	list, err := s.Sessions(ctx, "p", c.now().Add(-time.Hour))
	if err != nil || len(list) != 1 || list[0].EndedAt == nil {
		t.Errorf("sessions %+v %v", list, err)
	}
}

func TestUpdateAndRelations(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, _ := newStore(t)
	i := mustCreate(t, s, store.NewIssue{Title: "x", Labels: []string{"a"}})

	editIssue(t, s, i.ID)

	got, err := s.GetIssue(ctx, i.ID)
	if err != nil {
		t.Fatal(err)
	}

	checks := map[string]bool{
		"title":    got.Title == "y",
		"notes":    got.Notes == "first",
		"priority": got.Priority == 1,
		"type":     got.Type == store.TypeBug,
		"labels":   len(got.Labels) == 1 && got.Labels[0] == "b",
		"links":    len(got.Links) == 1,
		"comments": len(got.Comments) == 1,
		"estimate": got.EstActiveMin != nil && *got.EstActiveMin == 10,
		"basis":    got.EstBasis == "basis",
	}
	for field, ok := range checks {
		if !ok {
			t.Errorf("unexpected %s in %+v", field, got)
		}
	}

	list, err := s.ListIssues(ctx, store.Filter{
		Project: "p", Label: "b", Type: store.TypeBug,
		Statuses: []store.Status{store.StatusOpen},
	})
	if err != nil || len(list) != 1 {
		t.Errorf("filtered list %v %v", list, err)
	}
}

// editIssue applies one of each kind of edit to the issue id.
func editIssue(t *testing.T, s *store.Store, id string) {
	t.Helper()

	ctx := context.Background()
	title, note, prio, typ := "y", "first", 1, store.TypeBug
	link := store.Link{Kind: "pr", URL: "https://x/pull/1"}

	steps := []func() error{
		func() error {
			return s.UpdateIssue(ctx, "u", id, store.Patch{
				Title: &title, AppendNotes: &note, Priority: &prio, Type: &typ,
			})
		},
		func() error { return s.AddLabel(ctx, "u", id, "b") },
		func() error { return s.RemoveLabel(ctx, "u", id, "a") },
		func() error {
			added, err := s.AddLink(ctx, "u", id, link)
			if err != nil {
				return fmt.Errorf("first link: %w", err)
			}

			if !added {
				t.Error("new link not reported as added")
			}

			return nil
		},
		func() error {
			again, err := s.AddLink(ctx, "u", id, link)
			if err != nil {
				return fmt.Errorf("duplicate link: %w", err)
			}

			if again {
				t.Error("duplicate link reported as new")
			}

			return nil
		},
		func() error { return s.AddComment(ctx, "u", id, "hello") },
		func() error { return s.SetEstimate(ctx, "u", id, new(10), nil, "basis") },
	}

	for n, step := range steps {
		if err := step(); err != nil {
			t.Fatalf("step %d: %v", n, err)
		}
	}
}

func TestParse(t *testing.T) {
	t.Parallel()

	if _, err := store.ParseStatus("in-progress"); err != nil {
		t.Error(err)
	}

	if _, err := store.ParseStatus("nope"); !errors.Is(err, store.ErrInvalid) {
		t.Error("bad status accepted")
	}

	if typ, _ := store.ParseType("epic"); typ != store.TypeMilestone { //nolint:errcheck // value checked
		t.Errorf("epic -> %s", typ)
	}

	if _, err := store.ParseType("nope"); err == nil {
		t.Error("bad type accepted")
	}

	if _, err := store.ParseDepType("nope"); err == nil {
		t.Error("bad dep type accepted")
	}
}
