package pulls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Detail is read in small batches because GitHub answers 502 to one query for every PR's checks.
const (
	pageSize  = 100
	batchSize = 10
)

var errTooMany = errors.New("more open PRs than one page holds")

const searchQuery = `query { search(type: ISSUE, first: %d, query: %q) { total: issueCount
 nodes { ... on PullRequest { id } } } }`

const detailQuery = `query { nodes(ids: %s) { ... on PullRequest {
 number title url body is_draft: isDraft mergeable merge_state: mergeStateStatus
 decision: reviewDecision queued: isInMergeQueue base: baseRefName branch: headRefName
 author { login } repository { name: nameWithOwner }
 reviews(last: 20) { nodes { at: submittedAt state body author { login } } }
 threads: reviewThreads(first: 100) { nodes { resolved: isResolved comments(last: 1) { nodes { author { login } } } } }
 comments(last: 20) { nodes { at: createdAt author { login } } }
 commits(last: 1) { nodes { commit { at: committedDate rollup: statusCheckRollup { state
  contexts(first: 100) { nodes { ... on CheckRun { name status conclusion at: startedAt }
   ... on StatusContext { name: context conclusion: state at: createdAt } } } } } } }
} } }`

type author struct {
	Login string `json:"login"`
}

type list[T any] struct {
	Nodes []T `json:"nodes"`
}

type review struct {
	At     time.Time `json:"at"`
	Author author    `json:"author"`
	State  string    `json:"state"`
	Body   string    `json:"body"`
}

type thread struct {
	Comments list[struct {
		Author author `json:"author"`
	}] `json:"comments"`
	Resolved bool `json:"resolved"`
}

type check struct {
	At         *time.Time `json:"at"`
	Name       string     `json:"name"`
	Status     string     `json:"status"` // empty for a commit status, which has only a state
	Conclusion string     `json:"conclusion"`
}

type rollup struct {
	State    string      `json:"state"`
	Contexts list[check] `json:"contexts"`
}

type head struct {
	Commit struct {
		At     time.Time `json:"at"`
		Rollup rollup    `json:"rollup"`
	} `json:"commit"`
}

type node struct {
	Author     author `json:"author"`
	Repository struct {
		Name string `json:"name"`
	} `json:"repository"`
	Title      string       `json:"title"`
	URL        string       `json:"url"`
	Body       string       `json:"body"`
	Mergeable  string       `json:"mergeable"`
	MergeState string       `json:"merge_state"`
	Decision   string       `json:"decision"`
	Base       string       `json:"base"`
	Branch     string       `json:"branch"`
	Reviews    list[review] `json:"reviews"`
	Threads    list[thread] `json:"threads"`
	Comments   list[review] `json:"comments"`
	Commits    list[head]   `json:"commits"`
	Number     int          `json:"number"`
	Draft      bool         `json:"is_draft"`
	Queued     bool         `json:"queued"`
}

type response struct {
	Data struct {
		Nodes  []node `json:"nodes"`
		Search struct {
			Nodes []struct {
				ID string `json:"id"`
			} `json:"nodes"`
			Total int `json:"total"`
		} `json:"search"`
	} `json:"data"`
}

// Fetch reads the gh user's open PRs in repos (owner/name), failing rather than answering some of them.
func Fetch(ctx context.Context, repos []string) ([]PR, error) {
	search := "is:pr is:open author:@me repo:" + strings.Join(repos, " repo:")

	found, err := graphql(ctx, fmt.Sprintf(searchQuery, pageSize, search))
	if err != nil {
		return nil, err
	}

	if found.Data.Search.Total > pageSize {
		return nil, fmt.Errorf("%w: %d", errTooMany, found.Data.Search.Total)
	}

	ids := make([]string, 0, len(found.Data.Search.Nodes))
	for _, n := range found.Data.Search.Nodes {
		ids = append(ids, n.ID)
	}

	return details(ctx, ids)
}

func details(ctx context.Context, ids []string) ([]PR, error) {
	batches := slices.Collect(slices.Chunk(ids, batchSize))
	nodes := make([][]node, len(batches))
	errs := make([]error, len(batches))

	var wg sync.WaitGroup

	for k, batch := range batches {
		wg.Go(func() {
			quoted, err := json.Marshal(batch)
			if err != nil {
				errs[k] = fmt.Errorf("encoding PR ids: %w", err)

				return
			}

			r, err := graphql(ctx, fmt.Sprintf(detailQuery, quoted))
			if err != nil {
				errs[k] = err

				return
			}

			nodes[k] = r.Data.Nodes
		})
	}

	wg.Wait()

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	prs := make([]PR, 0, len(ids))

	for _, batch := range nodes {
		for k := range batch {
			prs = append(prs, read(&batch[k]))
		}
	}

	return prs, nil
}

func graphql(ctx context.Context, query string) (*response, error) {
	out, err := gh(ctx, query)
	if err != nil {
		out, err = gh(ctx, query) // GitHub answers the odd query with a 502
	}

	if err != nil {
		return nil, err
	}

	var r response
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, fmt.Errorf("reading gh output: %w", err)
	}

	return &r, nil
}

func gh(ctx context.Context, query string) ([]byte, error) {
	//nolint:gosec // G204: always gh; the query is built from repository names and node ids
	out, err := exec.CommandContext(ctx, "gh", "api", "graphql", "-f", "query="+query).Output()
	if err == nil {
		return out, nil
	}

	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return nil, fmt.Errorf("gh api graphql: %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}

	return nil, fmt.Errorf("gh api graphql: %w", err)
}

// read turns GitHub's answer for one PR into the facts its next step depends on.
func read(n *node) PR {
	p := PR{
		Repo: n.Repository.Name, Number: n.Number, Title: n.Title, URL: n.URL, Branch: n.Branch, Base: n.Base,
		Draft: n.Draft, Queued: n.Queued, Approved: n.Decision == "APPROVED" || n.Decision == "",
		Conflict: n.Mergeable == "CONFLICTING", Unsettled: n.Mergeable == "UNKNOWN", Blocked: n.MergeState == "BLOCKED",
		Steps: steps(n.Body),
	}

	if len(n.Commits.Nodes) > 0 {
		c := &n.Commits.Nodes[0].Commit
		p.HeadAt = c.At
		p.readChecks(&c.Rollup)
	}

	for _, t := range n.Threads.Nodes {
		if !t.Resolved && len(t.Comments.Nodes) > 0 && t.Comments.Nodes[0].Author != n.Author {
			p.Findings++
		}
	}

	var last review

	for _, r := range n.Reviews.Nodes {
		if r.Author != n.Author && r.At.After(last.At) {
			last = r
		}
	}

	p.ReviewedAt = last.At
	replied := slices.ContainsFunc(n.Comments.Nodes, func(c review) bool {
		return c.Author == n.Author && c.At.After(last.At)
	})
	p.Unanswered = !p.Approved && asksForChanges(&last) && !pushedAfter(n, last.At) && !replied

	return p
}

// asksForChanges reads the body too, because a review app may only be allowed to comment.
func asksForChanges(r *review) bool {
	return r.State == "CHANGES_REQUESTED" || strings.Contains(strings.ToLower(r.Body), "changes needed")
}

func pushedAfter(n *node, at time.Time) bool {
	return len(n.Commits.Nodes) > 0 && n.Commits.Nodes[0].Commit.At.After(at)
}

// readChecks sorts the head's checks into failed and pending, and moves HeadAt to the newest start.
func (p *PR) readChecks(r *rollup) {
	for _, c := range r.Contexts.Nodes {
		if c.At != nil && c.At.After(p.HeadAt) {
			p.HeadAt = *c.At
		}

		switch {
		case c.Status != "" && c.Status != "COMPLETED", slices.Contains([]string{"PENDING", "EXPECTED"}, c.Conclusion):
			p.Pending = append(p.Pending, c.Name)
		case !slices.Contains(passing, c.Conclusion):
			p.Failed = append(p.Failed, c.Name)
		}
	}

	if r.State == "FAILURE" && len(p.Failed) == 0 {
		p.Failed = []string{"a canceled check, or one past the first 100"}
	}

	if (r.State == "PENDING" || r.State == "EXPECTED") && len(p.Pending) == 0 {
		p.Pending = []string{"a check past the first 100"}
	}

	slices.Sort(p.Failed)
	slices.Sort(p.Pending)
	p.Failed, p.Pending = slices.Compact(p.Failed), slices.Compact(p.Pending)
}

// passing lists the conclusions that don't fail a PR; a canceled check has a newer run beside it.
var passing = []string{"SUCCESS", "NEUTRAL", "SKIPPED", "STALE", "CANCELLED"} //nolint:misspell // GitHub's spelling

var (
	boxRE        = regexp.MustCompile(`(?m)^\s*[-*] \[ \] (.+)$`)
	afterMergeRE = regexp.MustCompile(`(?i)\bafter (?:it |this |the |this PR )?(?:merge|deploy)`)
)

// steps answers the unticked checkboxes in a description, without the ones due after the merge.
func steps(body string) []string {
	var out []string

	for _, m := range boxRE.FindAllStringSubmatch(body, -1) {
		if !afterMergeRE.MatchString(m[1]) {
			out = append(out, strings.TrimSpace(m[1]))
		}
	}

	return out
}
