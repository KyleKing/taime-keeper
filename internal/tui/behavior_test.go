package tui_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kyleking/taime-keeper/internal/scenario"
	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/tui"
	"github.com/kyleking/taime-keeper/internal/tui/tuitest"
)

var cardHead = regexp.MustCompile(`question #\d+`)

// cardOf is the question card's heading in frame, "" when no question card is open.
func cardOf(frame string) string { return cardHead.FindString(frame) }

// newestFirst orders questions as the inbox lists them.
func newestFirst(qs []store.Question) []store.Question {
	out := slices.Clone(qs)
	slices.SortStableFunc(out, func(a, b store.Question) int {
		if c := b.AskedAt.Compare(a.AskedAt); c != 0 {
			return c
		}

		return int(b.ID - a.ID)
	})

	return out
}

// TestAnswering_SavesUnparksAndMovesOn answers a parked question with key presses alone.
func TestAnswering_SavesUnparksAndMovesOn(t *testing.T) {
	t.Parallel()

	f := open(t, "inbox")
	ctx := context.Background()

	asked, err := f.st.Questions(ctx, store.QuestionFilter{Project: scenario.ProjectKey, Open: true})
	if err != nil {
		t.Fatal(err)
	}

	asked = newestFirst(asked)

	at := onlyParker(t, f, asked)
	target, next := asked[at], asked[at+1]
	keys := slices.Repeat([]string{"j"}, at+1)
	want := fmt.Sprintf("question #%d", target.ID)

	if got := cardOf(f.run(t, 120, 40, keys...)); got != want {
		t.Fatalf("after %d presses of j the card is %q, want %q", len(keys), got, want)
	}

	f.model = tuitest.Send(t, f.model, tuitest.Keys("enter")...)
	f.model = tuitest.Send(t, f.model, tuitest.Text("use the vendor study")...)
	f.model = tuitest.Send(t, f.model, tuitest.Keys("enter")...)
	frame := tuitest.Frame(f.model)

	got, err := f.st.GetQuestion(ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}

	if got.Answer != "use the vendor study" || got.AnsweredAt == nil || got.AnsweredBy != "user:kyle" {
		t.Errorf("question #%d = %+v, want it answered", target.ID, got)
	}

	if issue, err := f.st.GetIssue(ctx, target.IssueID); err != nil || issue.Status != store.StatusOpen {
		t.Errorf("issue %s = %s (%v), want open once its only question is answered", target.IssueID, issue.Status, err)
	}

	if want := fmt.Sprintf("question #%d", next.ID); cardOf(frame) != want {
		t.Errorf("the cursor should move to %q, got %q:\n%s", want, cardOf(frame), frame)
	}

	if !strings.Contains(frame, fmt.Sprintf("answered #%d", target.ID)) {
		t.Errorf("want a status line confirming the answer:\n%s", frame)
	}
}

// TestRefresh_KeepsTheCursorOnItsItem puts a newer question above the selected one and reloads.
func TestRefresh_KeepsTheCursorOnItsItem(t *testing.T) {
	t.Parallel()

	f := open(t, "inbox")
	ctx := context.Background()

	before := cardOf(f.run(t, 120, 40, "j", "j", "j"))
	if before == "" {
		t.Fatal("no question card after three presses of j")
	}

	const arrived = "A question that arrived after the cursor moved"

	if _, err := f.st.Ask(ctx, "agent-new", scenario.ProjectKey, "", arrived, false); err != nil {
		t.Fatal(err)
	}

	f.model = tuitest.Send(t, f.model, f.fire())
	frame := tuitest.Frame(f.model)

	if got := cardOf(frame); got != before {
		t.Errorf("the card changed from %q to %q after a reload put a row above it:\n%s", before, got, frame)
	}

	if !strings.Contains(frame, "A question that arrived") {
		t.Errorf("the reload did not list the new question:\n%s", frame)
	}
}

// TestLogFilter_KeepsWhatTheQueryNames types a query on the Log tab, keeps it, and clears it with esc.
func TestLogFilter_KeepsWhatTheQueryNames(t *testing.T) {
	t.Parallel()

	const busyActor = "0b9f2a6d-4e17-4c83-a5d0-91e7f3c28b64"

	tests := []struct {
		query string
		want  store.EventFilter
	}{
		{"kind:closed", store.EventFilter{Kinds: []string{"closed"}}},
		{"kind:status actor:0b9f2a6d", store.EventFilter{Kinds: []string{"status"}, Actor: busyActor}},
	}

	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			t.Parallel()

			f := open(t, "busy")
			ctx := context.Background()

			tt.want.Project, tt.want.Limit = scenario.ProjectKey, tui.LogEvents

			kept, err := f.st.Events(ctx, tt.want)
			if err != nil {
				t.Fatal(err)
			}

			all, err := f.st.Events(ctx, store.EventFilter{Project: scenario.ProjectKey, Limit: tui.LogEvents})
			if err != nil {
				t.Fatal(err)
			}

			f.run(t, 120, 40, "5", "/")
			f.model = tuitest.Send(t, f.model, tuitest.Text(tt.query)...)
			f.model = tuitest.Send(t, f.model, tuitest.Keys("enter")...)

			frame := tuitest.Frame(f.model)
			if want := fmt.Sprintf("%d of %d", len(kept), len(all)); !strings.Contains(frame, want) {
				t.Errorf("want the filter line to say %q:\n%s", want, frame)
			}

			f.model = tuitest.Send(t, f.model, tuitest.Keys("esc")...)

			if frame := tuitest.Frame(f.model); strings.Contains(frame, " of ") {
				t.Errorf("esc should clear the filter:\n%s", frame)
			}
		})
	}
}

// onlyParker is the index of the first question that alone parks its issue and is not the last in the inbox.
func onlyParker(t *testing.T, f *fixture, asked []store.Question) int {
	t.Helper()

	for k := range asked[:len(asked)-1] {
		q := asked[k]

		i, err := f.st.GetIssue(context.Background(), q.IssueID)
		if err != nil || i.Status != store.StatusWaiting || i.WaitOn != store.WaitHuman {
			continue
		}

		shared := func(o store.Question) bool { return o.ID != q.ID && o.IssueID == i.ID }
		if !slices.ContainsFunc(asked, shared) {
			return k
		}
	}

	t.Fatal("the inbox scenario has no question that alone parks its issue")

	return 0
}
