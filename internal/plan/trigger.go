package plan

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/store"
)

// Ref is a GitHub issue or pull request.
type Ref struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
}

func (r Ref) String() string { return fmt.Sprintf("%s/%s#%d", r.Owner, r.Repo, r.Number) }

var refRE = regexp.MustCompile(
	`^(?:https://github\.com/([\w.-]+)/([\w.-]+)/(?:pull|issues)/(\d+)|([\w.-]+)/([\w.-]+)#(\d+))(?:$|[/?#])`)

// ParseRef reads a GitHub pull request or issue URL, or owner/repo#N.
func ParseRef(v string) (Ref, bool) {
	m := refRE.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return Ref{}, false
	}

	owner, repo, num := m[1], m[2], m[3]
	if owner == "" {
		owner, repo, num = m[4], m[5], m[6]
	}

	n, err := strconv.Atoi(num)

	return Ref{Owner: owner, Repo: repo, Number: n}, err == nil
}

// Trigger is what reopens a deferred issue: a moment, a GitHub issue or pull
// request closing (merged counts), or another tk issue closing. Exactly one
// field is set.
type Trigger struct {
	At    time.Time `json:"at,omitzero"`
	Ref   *Ref      `json:"ref,omitempty"`
	Issue string    `json:"issue,omitempty"`
}

// Stored forms of a trigger, as kept in store.Issue.Until.
const (
	storedAt    = "at:"
	storedRef   = "gh:"
	storedIssue = "issue:"
)

// ErrTrigger is wrapped by every trigger that does not parse.
var ErrTrigger = errors.New("trigger")

// Stored answers the form store.Issue.Until keeps.
func (t Trigger) Stored() string {
	switch {
	case t.Ref != nil:
		return storedRef + t.Ref.String()
	case t.Issue != "":
		return storedIssue + t.Issue
	default:
		return storedAt + t.At.UTC().Format(time.RFC3339)
	}
}

// ParseTrigger reads a trigger in its stored form.
func ParseTrigger(v string) (Trigger, error) {
	switch {
	case strings.HasPrefix(v, storedAt):
		at, err := time.Parse(time.RFC3339, strings.TrimPrefix(v, storedAt))
		if err != nil {
			return Trigger{}, fmt.Errorf("%w %q: %w", ErrTrigger, v, err)
		}

		return Trigger{At: at}, nil
	case strings.HasPrefix(v, storedRef):
		if r, ok := ParseRef(strings.TrimPrefix(v, storedRef)); ok {
			return Trigger{Ref: &r}, nil
		}
	case strings.HasPrefix(v, storedIssue):
		return Trigger{Issue: strings.TrimPrefix(v, storedIssue)}, nil
	}

	return Trigger{}, fmt.Errorf("%w %q", ErrTrigger, v)
}

// ReadTrigger reads a trigger as typed: a GitHub PR or issue (URL or
// owner/repo#N), a moment (RFC 3339, or YYYY-MM-DDTHH:MM in local time), a day
// (YYYY-MM-DD or a weekday, firing at its start), a tk issue that resolve
// finds, or a delay from now (3d, 24h).
func ReadTrigger(v string, now time.Time, resolve func(string) (string, error)) (Trigger, error) {
	if r, ok := ParseRef(v); ok {
		return Trigger{Ref: &r}, nil
	}

	if at, ok := parseMoment(v, time.Local); ok { //nolint:gosmopolitan // moments without an offset are the user's
		return Trigger{At: at}, nil
	}

	if day, err := ParseDue(v, now); err == nil && day != "" {
		end, _ := DueEnd(day)

		return Trigger{At: end.AddDate(0, 0, -1)}, nil
	}

	if id, err := resolve(v); err == nil {
		return Trigger{Issue: id}, nil
	}

	if m, err := ParseMinutes(v); err == nil && m > 0 {
		return Trigger{At: now.Add(time.Duration(m) * time.Minute).Truncate(time.Minute)}, nil
	}

	return Trigger{}, fmt.Errorf("%w %q (want a PR or issue URL, owner/repo#N, a tk issue id, YYYY-MM-DD, "+
		"YYYY-MM-DDTHH:MM, a weekday, or a delay like 3d)", ErrTrigger, v)
}

func parseMoment(v string, loc *time.Location) (time.Time, bool) {
	if at, err := time.Parse(time.RFC3339, v); err == nil {
		return at, true
	}

	for _, layout := range []string{"2006-01-02T15:04Z07:00", "2006-01-02T15:04Z"} {
		if at, err := time.Parse(layout, v); err == nil {
			return at, true
		}
	}

	at, err := time.ParseInLocation("2006-01-02T15:04", v, loc)

	return at, err == nil
}

// Text renders the trigger as the condition that ends the deferral.
func (t Trigger) Text() string {
	switch {
	case t.Ref != nil:
		return t.Ref.String() + " merges or closes"
	case t.Issue != "":
		return t.Issue + " closes"
	}

	at := t.At.Local() //nolint:gosmopolitan // trigger days are the user's
	if at.Hour() == 0 && at.Minute() == 0 {
		return at.Format("Mon Jan 2")
	}

	return at.Format("Mon Jan 2 15:04")
}

// Fired answers why t has fired, or "" when it has not. A ref fires once
// states, the known GitHub states, holds MERGED or CLOSED for it.
func (t Trigger) Fired(now time.Time, g *Graph, states map[Ref]string) string {
	switch {
	case t.Ref != nil:
		if st := states[*t.Ref]; st == "MERGED" || st == "CLOSED" {
			return t.Ref.String() + " " + strings.ToLower(st)
		}
	case t.Issue != "":
		if i := g.Issue(t.Issue); i != nil && i.Status == store.StatusClosed {
			return t.Issue + " closed"
		}
	case !now.Before(t.At):
		return "reached " + t.Text()
	}

	return ""
}

// Deferral is a deferred issue and what brings it back. Trigger is nil when
// the issue waits for someone to reopen it.
type Deferral struct {
	Trigger *Trigger    `json:"trigger,omitempty"`
	From    string      `json:"discovered_from,omitempty"`
	Issue   store.Issue `json:"issue"`
}

// Deferred answers every deferred issue with its trigger: timed ones soonest
// first, then those waiting on GitHub or another issue, then those with none.
func (g *Graph) Deferred() []Deferral {
	var out []Deferral

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Status != store.StatusDeferred {
			continue
		}

		d := Deferral{Issue: *i, From: g.from[i.ID]}
		if t, err := ParseTrigger(i.Until); err == nil {
			d.Trigger = &t
		}

		out = append(out, d)
	}

	rank := func(d *Deferral) (int, time.Time) {
		switch {
		case d.Trigger == nil:
			return 2, time.Time{} //nolint:mnd // order of the three kinds
		case d.Trigger.At.IsZero():
			return 1, time.Time{}
		default:
			return 0, d.Trigger.At
		}
	}

	sort.SliceStable(out, func(a, b int) bool {
		ra, ta := rank(&out[a])
		rb, tb := rank(&out[b])

		if ra != rb {
			return ra < rb
		}

		return ta.Before(tb)
	})

	return out
}

// Refs answers the GitHub refs deferred issues wait on, for one state query.
func (g *Graph) Refs() []Ref {
	var out []Ref

	deferred := g.Deferred()
	for k := range deferred {
		if t := deferred[k].Trigger; t != nil && t.Ref != nil {
			out = append(out, *t.Ref)
		}
	}

	return out
}

// Wakes answers each deferred issue whose trigger has fired, with why.
func (g *Graph) Wakes(now time.Time, states map[Ref]string) map[string]string {
	out := map[string]string{}

	deferred := g.Deferred()
	for k := range deferred {
		if t := deferred[k].Trigger; t != nil {
			if why := t.Fired(now, g, states); why != "" {
				out[deferred[k].Issue.ID] = why
			}
		}
	}

	return out
}

// FollowupsDue answers follow-ups that are open or in progress: their trigger
// fired, or they never had one. Ordered by priority, then age.
func (g *Graph) FollowupsDue() []store.Issue {
	var out []store.Issue

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Type == store.TypeFollowup && (i.Status == store.StatusOpen || i.Status == store.StatusInProgress) {
			out = append(out, *i)
		}
	}

	sortByPriority(out)

	return out
}

// DiscoveredFrom answers the issue id was discovered from, or "".
func (g *Graph) DiscoveredFrom(id string) string { return g.from[id] }

// Handoffs answers the issues carrying a handoff that actor should read:
// those it holds in progress, then ready ones.
func (g *Graph) Handoffs(actor string) []store.Issue {
	var out []store.Issue

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Handoff != nil && i.Status == store.StatusInProgress && i.Assignee == actor {
			out = append(out, *i)
		}
	}

	ready := g.Ready()
	for k := range ready {
		if ready[k].Handoff != nil {
			out = append(out, ready[k])
		}
	}

	return out
}
