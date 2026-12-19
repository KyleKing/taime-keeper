package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kyleking/taime-keeper/internal/cli"
	"github.com/kyleking/taime-keeper/internal/pulls"
)

// openPRs stubs GitHub with n PRs that each have one unanswered finding, and one approved PR
// whose description leaves a step for a person and one for after the merge.
func openPRs(t *testing.T, h *harness, n int) {
	t.Helper()
	t.Setenv("TK_PROJECT", "github.com/acme/rocket")

	at := h.now.Add(-2 * time.Hour).Format(time.RFC3339)
	list := func(v any) map[string]any { return map[string]any{"nodes": []any{v}} }
	obj := func(number int, body, decision string, resolved bool) map[string]any {
		login := func(who string) map[string]any { return map[string]any{"login": who} }

		return map[string]any{
			"number": number, "title": fmt.Sprintf("feat: part %d", number), "body": body, "decision": decision,
			"url": fmt.Sprintf("https://github.com/acme/rocket/pull/%d", number), "mergeable": "MERGEABLE",
			"merge_state": "CLEAN", "base": "main", "branch": fmt.Sprintf("part-%d", number), "author": login("kyle"),
			"repository": map[string]any{"name": "acme/rocket"},
			"reviews":    list(map[string]any{"at": at, "state": decision, "author": login("bot")}),
			"threads": list(map[string]any{
				"resolved": resolved, "comments": list(map[string]any{"author": login("bot")}),
			}),
			"commits": list(map[string]any{"commit": map[string]any{"at": at}}),
		}
	}

	body := "- [ ] Set the token\n- [ ] After deploy, check the page\n- [x] Done"
	nodes := append(make([]any, 0, n+1), obj(100, body, "APPROVED", true))

	for k := range n {
		nodes = append(nodes, obj(k+1, "", "APPROVED", false))
	}

	raw, err := json.Marshal(map[string]any{"data": map[string]any{
		"search": map[string]any{"total": len(nodes), "nodes": []any{map[string]any{"id": "PR_1"}}}, "nodes": nodes,
	}})
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "gh.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GH_STUB_RESPONSE", path)
}

func TestNext_OpenPRsComeBeforeNewWork(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	openPRs(t, h, pulls.Limit+1)

	fresh := strings.TrimSpace(h.ok("create", "New idea", "-q"))

	out := h.ok("next")
	h.contains(out, "21 to move, 21 of them past draft (limit 20)",
		"answer 1 finding · feat: part 1\n", "- Set the token",
		"Refused in other lanes")

	if strings.Contains(out, "check the page") {
		t.Errorf("a step due after the merge should not hold the PR:\n%s", out)
	}

	h.contains(h.ok("list", "--ready"), "21 to move", "first: rocket#1: answer 1 finding", "New idea")

	out, err := h.run("start", fresh)
	if !errors.Is(err, cli.ErrTooManyPRs) {
		t.Fatalf("starting new work over the limit: %v\n%s", err, out)
	}

	if _, err := h.run("create", "Another idea", "--start"); !errors.Is(err, cli.ErrTooManyPRs) {
		t.Errorf("create --start should be refused too: %v", err)
	}

	h.contains(h.ok("start", fresh, "--new", "Kyle asked"), "in_progress "+fresh)
	h.contains(h.ok("start", fresh), "in_progress "+fresh)

	// A claimed PR stops counting, so the next new item may start.
	h.contains(h.ok("start", "rocket#1"), "Land rocket#1: feat: part 1")
	h.contains(h.ok("start", "rocket#1"), "Land rocket#1: feat: part 1")
	h.contains(h.ok("next"), "20 to move", "an agent has it")
	h.contains(h.ok("create", "Third idea", "--start"), "created", "20 to move")
}
