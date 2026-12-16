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

	"github.com/kyleking/taime-keeper/internal/store"
)

// ghTimeout bounds the one GitHub query a status check makes.
const ghTimeout = 10 * time.Second

var prURLRE = regexp.MustCompile(`^https://github\.com/([\w.-]+)/([\w.-]+)/pull/(\d+)`)

type prRef struct {
	owner, repo string
	number      int
}

func (p prRef) String() string { return fmt.Sprintf("%s/%s#%d", p.owner, p.repo, p.number) }

func parsePR(url string) (prRef, bool) {
	m := prURLRE.FindStringSubmatch(url)
	if m == nil {
		return prRef{}, false
	}

	n, err := strconv.Atoi(m[3])

	return prRef{owner: m[1], repo: m[2], number: n}, err == nil
}

// closeMerged closes waiting issues whose linked PRs have all merged, asking
// GitHub through gh in one query. It answers the close reason by issue id; a
// failed query is a warning, so status still renders offline.
func (a *app) closeMerged(ctx context.Context) map[string]string {
	waiting, err := a.st.ListIssues(ctx, store.Filter{
		Project: a.proj.Key, Statuses: []store.Status{store.StatusWaiting},
	})
	if err != nil {
		a.warnf("checking linked PRs: %v", err)

		return nil
	}

	prs := map[string][]prRef{}

	var all []prRef

	for k := range waiting {
		full, err := a.st.GetIssue(ctx, waiting[k].ID)
		if err != nil {
			continue
		}

		for _, l := range full.Links {
			if p, ok := parsePR(l.URL); ok && l.Kind == "pr" {
				prs[full.ID] = append(prs[full.ID], p)
				all = append(all, p)
			}
		}
	}

	if len(all) == 0 {
		return nil
	}

	states, err := prStates(ctx, all)
	if err != nil {
		a.warnf("checking linked PRs: %v", err)

		return nil
	}

	closed := map[string]string{}

	for id, refs := range prs {
		if slices.ContainsFunc(refs, func(p prRef) bool { return states[p] != "MERGED" }) {
			continue
		}

		names := make([]string, 0, len(refs))
		for _, p := range refs {
			names = append(names, p.String())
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

// prStates answers each PR's state (MERGED, OPEN, CLOSED) from one GraphQL query.
func prStates(ctx context.Context, refs []prRef) (map[prRef]string, error) {
	slices.SortFunc(refs, func(x, y prRef) int { return strings.Compare(x.String(), y.String()) })
	refs = slices.Compact(refs)

	var q strings.Builder

	q.WriteString("query {")

	for k, p := range refs {
		fmt.Fprintf(&q, " p%d: repository(owner: %q, name: %q) { pullRequest(number: %d) { state } }",
			k, p.owner, p.repo, p.number)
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
			PullRequest *struct {
				State string `json:"state"`
			} `json:"pullRequest"` //nolint:tagliatelle // GitHub's field name
		} `json:"data"`
	}

	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("reading gh output: %w", err)
	}

	states := map[prRef]string{}

	for k, p := range refs {
		if r := resp.Data["p"+strconv.Itoa(k)]; r != nil && r.PullRequest != nil {
			states[p] = r.PullRequest.State
		}
	}

	return states, nil
}
