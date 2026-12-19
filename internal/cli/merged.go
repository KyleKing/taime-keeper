package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

// ghTimeout bounds the one GitHub query a status check makes.
const ghTimeout = 10 * time.Second

// reconcile applies what changed outside tk: it closes in-progress and waiting
// issues whose linked PRs have all merged, then reopens deferred issues whose trigger fired.
// Offline, or with TK_OFFLINE set, it skips the GitHub query, so only time and
// tk-issue triggers fire.
// It answers the close reasons and the wake reasons by issue id; a failed query
// is a warning, so status still renders offline.
func (a *app) reconcile(ctx context.Context, online bool) (map[string]string, map[string]string) {
	prs := a.heldPRs(ctx)

	var states map[plan.Ref]string

	if online && !a.offline {
		refs := slices.Concat(slices.Concat(mapValues(prs)...), a.deferredRefs(ctx))
		if len(refs) > 0 {
			var err error
			if states, err = refStates(ctx, refs); err != nil {
				a.warnf("checking GitHub: %v", err)
			}
		}
	}

	return a.closeMerged(ctx, prs, states), a.wake(ctx, states)
}

func mapValues[K comparable, V any](m map[K]V) []V {
	out := make([]V, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}

	return out
}

var commentPRRE = regexp.MustCompile(`https://github\.com/[\w.-]+/[\w.-]+/pull/\d+`)

// heldPRs answers the PRs linked to, or named by URL in a comment on, each in-progress or waiting issue.
func (a *app) heldPRs(ctx context.Context) map[string][]plan.Ref {
	waiting, err := a.st.ListIssues(ctx, store.Filter{
		Project: a.proj.Key, Statuses: []store.Status{store.StatusInProgress, store.StatusWaiting},
	})
	if err != nil {
		a.warnf("checking linked PRs: %v", err)

		return nil
	}

	prs := map[string][]plan.Ref{}

	for k := range waiting {
		full, err := a.st.GetIssue(ctx, waiting[k].ID)
		if err != nil {
			continue
		}

		var urls []string

		for _, l := range full.Links {
			if l.Kind == "pr" {
				urls = append(urls, l.URL)
			}
		}

		for _, c := range full.Comments {
			urls = append(urls, commentPRRE.FindAllString(c.Text, -1)...)
		}

		for _, url := range urls {
			if r, ok := plan.ParseRef(url); ok && !slices.Contains(prs[full.ID], r) {
				prs[full.ID] = append(prs[full.ID], r)
			}
		}
	}

	return prs
}

func (a *app) deferredRefs(ctx context.Context) []plan.Ref {
	g, err := a.graph(ctx, false)
	if err != nil {
		return nil
	}

	return g.Refs()
}

// closeMerged closes each in-progress or waiting issue whose linked PRs all merged.
func (a *app) closeMerged(ctx context.Context, prs map[string][]plan.Ref, states map[plan.Ref]string,
) map[string]string {
	closed := map[string]string{}

	for id, refs := range prs {
		if states == nil || slices.ContainsFunc(refs, func(r plan.Ref) bool { return states[r] != "MERGED" }) {
			continue
		}

		names := make([]string, 0, len(refs))
		for _, r := range refs {
			names = append(names, r.String())
		}

		reason := "linked PRs merged: " + strings.Join(names, ", ")

		t := store.Transition{Status: store.StatusClosed, Reason: reason}
		if _, err := a.st.SetStatus(ctx, a.actor, id, t); err != nil {
			a.warnf("closing %s: %v", id, err)

			continue
		}

		closed[id] = reason
	}

	return closed
}

// wake reopens deferred issues whose trigger fired, reading the graph after
// closeMerged so an issue it closed wakes what waited on it.
func (a *app) wake(ctx context.Context, states map[plan.Ref]string) map[string]string {
	g, err := a.graph(ctx, false)
	if err != nil {
		a.warnf("checking deferred issues: %v", err)

		return nil
	}

	woken := map[string]string{}

	for id, why := range g.Wakes(a.now(), states) {
		t := store.Transition{Status: store.StatusOpen, Reason: why}
		if _, err := a.st.SetStatus(ctx, a.actor, id, t); err != nil {
			a.warnf("reopening %s: %v", id, err)

			continue
		}

		woken[id] = why
	}

	return woken
}

// refStates answers each ref's state (MERGED, OPEN, CLOSED) from one GraphQL query.
func refStates(ctx context.Context, refs []plan.Ref) (map[plan.Ref]string, error) {
	slices.SortFunc(refs, func(x, y plan.Ref) int { return strings.Compare(x.String(), y.String()) })
	refs = slices.Compact(refs)

	var q strings.Builder

	q.WriteString("query {")

	for k, r := range refs {
		fmt.Fprintf(&q, " p%d: repository(owner: %q, name: %q) { issueOrPullRequest(number: %d) "+
			"{ ... on Issue { state } ... on PullRequest { state } } }", k, r.Owner, r.Repo, r.Number)
	}

	q.WriteString(" }")

	ctx, cancel := context.WithTimeout(ctx, ghTimeout)
	defer cancel()

	//nolint:gosec // G204: always gh; the query is built from parsed owner, repo, and number
	out, err := exec.CommandContext(ctx, "gh", "api", "graphql", "-f", "query="+q.String()).Output()
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("gh api graphql: %w", err)
	}

	var resp struct {
		Data map[string]*struct {
			Item *struct {
				State string `json:"state"`
			} `json:"issueOrPullRequest"` //nolint:tagliatelle // GitHub's field name
		} `json:"data"`
	}

	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("reading gh output: %w", err)
	}

	states := map[plan.Ref]string{}

	for k, r := range refs {
		if v := resp.Data["p"+strconv.Itoa(k)]; v != nil && v.Item != nil {
			states[r] = v.Item.State
		}
	}

	return states, nil
}
