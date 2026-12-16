package scenario

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

const (
	minute = time.Minute
	hour   = time.Hour
	day    = 24 * time.Hour
)

const human = "dana"

// prio is a priority where the zero value means the default, P2.
type prio int

const (
	p0 prio = iota + 1
	p1
	p2
	p3
	p4
)

func (p prio) value() int {
	if p == 0 {
		return 2 //nolint:mnd // P2 is the default priority
	}

	return int(p) - 1
}

// issue describes one issue to create. Estimates are in minutes, parent and
// blockedBy name other issues by their scenario key, and zero values mean unset.
type issue struct {
	title     string
	desc      string
	accept    string
	basis     string
	parent    string
	due       string
	typ       store.Type
	labels    []string
	blockedBy []string
	pri       prio
	est, wait int
}

type sessionSpec struct {
	id, worktree, branch string
	started, seen, ended time.Duration // how long before now; ended is zero while the session is live
	tools, work          int
}

// closedWork is an issue that was created, worked by one session, and closed.
type closedWork struct {
	key, sess, reason string
	segs              []segment
	issue             issue
	created, start    time.Duration
}

type segment struct {
	waitOn string
	dur    time.Duration
}

func active(d time.Duration) segment { return segment{dur: d} }

func waiting(on string, d time.Duration) segment { return segment{waitOn: on, dur: d} }

type step struct {
	at  time.Time
	run func(context.Context) error
}

// seeder records a scenario's history as steps, then replays them in time order
// against a store whose clock it drives, so events land in chronological order
// however the scenario is written.
type seeder struct {
	now       time.Time
	clock     time.Time
	st        *store.Store
	ids       map[string]string
	questions map[string]int64
	sessions  map[string]sessionSpec
	steps     []step
	slots     int
	snapshots bool
}

func newSeeder(now time.Time) *seeder {
	return &seeder{
		now: now, clock: now, slots: 1,
		ids: map[string]string{}, questions: map[string]int64{}, sessions: map[string]sessionSpec{},
	}
}

func (s *seeder) at(ago time.Duration, run func(context.Context) error) {
	s.steps = append(s.steps, step{at: s.now.Add(-ago), run: run})
}

// due answers the local day offset days from today, the way plan.DueEnd reads it.
func (s *seeder) due(days int) string {
	local := s.now.In(time.Local) //nolint:gosmopolitan // due days are the user's

	return local.AddDate(0, 0, days).Format("2006-01-02")
}

func (s *seeder) in(d time.Duration) time.Time { return s.now.Add(d) }

var errUnknownKey = errors.New("unknown scenario key")

func (s *seeder) id(key string) (string, error) {
	id, ok := s.ids[key]
	if !ok {
		return "", fmt.Errorf("%w %q", errUnknownKey, key)
	}

	return id, nil
}

func minutesPtr(n int) *int {
	if n == 0 {
		return nil
	}

	return &n
}

func (s *seeder) create(key string, ago time.Duration, by string, in issue) {
	s.at(ago, func(ctx context.Context) error {
		if in.typ == "" {
			in.typ = store.TypeGoal
		}

		ni := store.NewIssue{
			Project: ProjectKey, Title: in.title, Description: in.desc, Acceptance: in.accept,
			EstBasis: in.basis, Due: in.due, Type: in.typ, Labels: in.labels, Priority: in.pri.value(),
			EstActiveMin: minutesPtr(in.est), EstWaitMin: minutesPtr(in.wait),
		}

		var err error
		if in.parent != "" {
			if ni.Parent, err = s.id(in.parent); err != nil {
				return err
			}
		}

		for _, b := range in.blockedBy {
			id, err := s.id(b)
			if err != nil {
				return err
			}

			ni.BlockedBy = append(ni.BlockedBy, id)
		}

		got, err := s.st.CreateIssue(ctx, by, ni)
		if err != nil {
			return fmt.Errorf("creating %s: %w", key, err)
		}

		s.ids[key] = got.ID

		return nil
	})
}

func (s *seeder) transition(key string, ago time.Duration, by string, t store.Transition) {
	s.at(ago, func(ctx context.Context) error {
		id, err := s.id(key)
		if err != nil {
			return err
		}

		if _, err := s.st.SetStatus(ctx, by, id, t); err != nil {
			return fmt.Errorf("moving %s to %s: %w", key, t.Status, err)
		}

		return nil
	})
}

func (s *seeder) claim(key string, ago time.Duration, sess string) {
	s.at(ago, func(ctx context.Context) error {
		id, err := s.id(key)
		if err != nil {
			return err
		}

		sp := s.sessions[sess]
		t := store.Transition{Status: store.StatusInProgress, Assignee: sess, Worktree: sp.worktree, Branch: sp.branch}

		if _, err := s.st.SetStatus(ctx, sess, id, t); err != nil {
			return fmt.Errorf("claiming %s: %w", key, err)
		}

		return nil
	})
}

func (s *seeder) park(key string, ago time.Duration, by, on string) {
	s.transition(key, ago, by, store.Transition{Status: store.StatusWaiting, WaitOn: on})
}

func (s *seeder) reopen(key string, ago time.Duration, by, reason string) {
	s.transition(key, ago, by, store.Transition{Status: store.StatusOpen, Reason: reason})
}

func (s *seeder) finish(key string, ago time.Duration, by, reason string) {
	s.transition(key, ago, by, store.Transition{Status: store.StatusClosed, Reason: reason})

	if s.snapshots {
		s.snapshot(ago, by, "close")
	}
}

func (s *seeder) deferUntil(key string, ago time.Duration, by string, at time.Time) {
	s.transition(key, ago, by, store.Transition{Status: store.StatusDeferred, Until: plan.Trigger{At: at}.Stored()})
}

func (s *seeder) deferOnIssue(key string, ago time.Duration, by, other string) {
	s.at(ago, func(ctx context.Context) error {
		id, err := s.id(key)
		if err != nil {
			return err
		}

		otherID, err := s.id(other)
		if err != nil {
			return err
		}

		t := store.Transition{Status: store.StatusDeferred, Until: plan.Trigger{Issue: otherID}.Stored()}
		if _, err := s.st.SetStatus(ctx, by, id, t); err != nil {
			return fmt.Errorf("deferring %s: %w", key, err)
		}

		return nil
	})
}

// ran replays work on key: a claim at start by sess, then each segment in turn,
// closing with reason when it is not empty. A trailing active segment leaves the
// issue in progress and a trailing waiting segment leaves it waiting, so the
// last segment's length only counts when the issue closes.
func (s *seeder) ran(key string, start time.Duration, sess, reason string, segs ...segment) {
	cursor := start

	for _, g := range segs {
		if g.waitOn == "" {
			s.claim(key, cursor, sess)
		} else {
			s.park(key, cursor, sess, g.waitOn)
		}

		cursor -= g.dur
	}

	if reason != "" {
		s.finish(key, cursor, sess, reason)
	}
}

func (s *seeder) comment(key string, ago time.Duration, by, text string) {
	s.at(ago, func(ctx context.Context) error {
		id, err := s.id(key)
		if err != nil {
			return err
		}

		return s.st.AddComment(ctx, by, id, text)
	})
}

func (s *seeder) link(key string, ago time.Duration, by string, l store.Link) {
	s.at(ago, func(ctx context.Context) error {
		id, err := s.id(key)
		if err != nil {
			return err
		}

		if _, err := s.st.AddLink(ctx, by, id, l); err != nil {
			return fmt.Errorf("linking %s: %w", key, err)
		}

		return nil
	})
}

func (s *seeder) discoveredFrom(key, from string, ago time.Duration, by string) {
	s.at(ago, func(ctx context.Context) error {
		id, err := s.id(key)
		if err != nil {
			return err
		}

		fromID, err := s.id(from)
		if err != nil {
			return err
		}

		return s.st.AddDep(ctx, by, id, fromID, store.DepDiscoveredFrom)
	})
}

func (s *seeder) handoff(key string, ago time.Duration, by string, h store.Handoff) {
	s.at(ago, func(ctx context.Context) error {
		id, err := s.id(key)
		if err != nil {
			return err
		}

		if _, err := s.st.SetHandoff(ctx, by, id, h, nil); err != nil {
			return fmt.Errorf("handing off %s: %w", key, err)
		}

		return nil
	})
}

func (s *seeder) ask(qkey string, ago time.Duration, by, issueKey, text string, park bool) {
	s.at(ago, func(ctx context.Context) error {
		var id string

		if issueKey != "" {
			var err error
			if id, err = s.id(issueKey); err != nil {
				return err
			}
		}

		q, err := s.st.Ask(ctx, by, ProjectKey, id, text, park)
		if err != nil {
			return fmt.Errorf("asking %s: %w", qkey, err)
		}

		s.questions[qkey] = q.ID

		return nil
	})
}

func (s *seeder) answer(qkey string, ago time.Duration, by, text string) {
	s.at(ago, func(ctx context.Context) error {
		if _, err := s.st.Answer(ctx, by, s.questions[qkey], text); err != nil {
			return fmt.Errorf("answering %s: %w", qkey, err)
		}

		return nil
	})
}

func (s *seeder) delivered(qkey string, ago time.Duration) {
	s.at(ago, func(ctx context.Context) error {
		return s.st.MarkDelivered(ctx, []int64{s.questions[qkey]})
	})
}

func (s *seeder) session(sp sessionSpec) {
	s.sessions[sp.id] = sp

	s.at(sp.started, func(ctx context.Context) error {
		if _, err := s.st.TouchSession(ctx, store.Session{
			ID: sp.id, Project: ProjectKey, Worktree: sp.worktree,
			Branch: sp.branch,
		}); err != nil {
			return fmt.Errorf("starting session: %w", err)
		}

		return s.st.RecordEvent(ctx, store.Event{
			Project: ProjectKey, Actor: sp.id, Kind: "session_start", NewValue: "startup",
		})
	})

	s.at(min(sp.seen+3*minute, sp.started), func(ctx context.Context) error {
		return s.st.SessionPrompt(ctx, sp.id)
	})

	s.at(sp.seen, func(ctx context.Context) error {
		for k := range sp.tools {
			if err := s.st.SessionToolCall(ctx, sp.id, k < sp.work); err != nil {
				return fmt.Errorf("counting tool call: %w", err)
			}
		}

		return nil
	})

	if sp.ended == 0 {
		return
	}

	s.at(sp.ended, func(ctx context.Context) error {
		if err := s.st.EndSession(ctx, sp.id); err != nil {
			return fmt.Errorf("ending session: %w", err)
		}

		return s.st.RecordEvent(ctx, store.Event{
			Project: ProjectKey, Actor: sp.id, Kind: "session_end", NewValue: "other",
		})
	})
}

// snapshot appends a forecast event shaped like the one tk records on close.
func (s *seeder) snapshot(ago time.Duration, by, trigger string) {
	s.at(ago, func(ctx context.Context) error {
		issues, err := s.st.ListIssues(ctx, store.Filter{Project: ProjectKey})
		if err != nil {
			return fmt.Errorf("reading issues for a snapshot: %w", err)
		}

		deps, err := s.st.Deps(ctx, ProjectKey)
		if err != nil {
			return fmt.Errorf("reading dependencies for a snapshot: %w", err)
		}

		f := plan.NewGraph(issues, deps).Forecast(s.clock, s.slots)

		closed := 0

		for k := range issues {
			if issues[k].Status == store.StatusClosed {
				closed++
			}
		}

		return s.st.RecordEvent(ctx, store.Event{
			Project: ProjectKey, Actor: by, Kind: "snapshot", NewValue: trigger,
			Data: map[string]any{
				"open_leaves": f.Open, "closed": closed, "remaining_active_min": math.Round(f.ActiveMin),
				"remaining_wait_min": math.Round(f.WaitMin), "critical_path_min": math.Round(f.CriticalMin),
				"projected_min": math.Round(f.ParallelMin), "eta": f.ETA, "slots": f.Slots,
				"unestimated": f.Unestimated, "active_factor": f.Calibration.ActiveFactor,
			},
		})
	})
}

var errFuture = errors.New("scenario step after now")

// replay runs every step in time order. The project is created an hour before
// the first step.
func (s *seeder) replay(ctx context.Context) error {
	sort.SliceStable(s.steps, func(a, b int) bool { return s.steps[a].at.Before(s.steps[b].at) })

	s.clock = s.now.Add(-hour)
	if len(s.steps) > 0 {
		s.clock = s.steps[0].at.Add(-hour)
	}

	if _, err := s.st.EnsureProject(ctx, ProjectKey, ProjectPrefix, false); err != nil {
		return fmt.Errorf("creating project: %w", err)
	}

	for k := range s.steps {
		if s.steps[k].at.After(s.now) {
			return fmt.Errorf("%w: step %d at %s", errFuture, k, s.steps[k].at.Format(time.RFC3339))
		}

		s.clock = s.steps[k].at

		if err := s.steps[k].run(ctx); err != nil {
			return fmt.Errorf("step %d at %s: %w", k, s.clock.Format(time.RFC3339), err)
		}
	}

	return nil
}

// history creates and replays each work item.
func (s *seeder) history(works []closedWork) {
	for k := range works {
		w := &works[k]
		s.create(w.key, w.created, human, w.issue)
		s.ran(w.key, w.start, w.sess, w.reason, w.segs...)
	}
}
