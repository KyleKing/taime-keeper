package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const transcriptSession = "aaaaaaaa-0000-0000-0000-000000000001"

func wantEqual(t *testing.T, what string, got, want any) {
	t.Helper()

	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func mustNot(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

type sessionJSON struct {
	PRs []struct {
		URL   string   `json:"url"`
		Rules []string `json:"rules"`
	} `json:"prs"`
	Record struct {
		Requests []string `json:"requests"`
		Answers  []struct {
			Answer string `json:"answer"`
		} `json:"answers"`
		Branches []string `json:"branches"`
		Commits  []string `json:"commits"`
		Failures int      `json:"failures"`
		Retries  int      `json:"retries"`
	} `json:"record"`
}

func TestSessions_IndexChangedAndNamePRsByRule(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	config := t.TempDir()
	h.env["CLAUDE_CONFIG_DIR"] = config

	path := filepath.Join(config, "projects", "-work-project", transcriptSession+".jsonl")
	mustNot(t, os.MkdirAll(filepath.Dir(path), 0o700))

	fixture, err := os.ReadFile(filepath.Join("testdata", "transcript.jsonl"))
	mustNot(t, err)
	mustNot(t, os.WriteFile(path, fixture, 0o600)) //nolint:gosec // G703: path is under t.TempDir()

	gitSteps := [][]string{{"init", "-q", "-b", "fix/retry-loop"}, {"commit", "-q", "--allow-empty", "-m", "init"}}
	for _, args := range gitSteps {
		//nolint:gosec // G204: fixed git invocation in a temp dir
		git := exec.CommandContext(t.Context(), "git", args...)
		git.Dir = h.dir
		mustNot(t, git.Run())
	}

	h.ok("init", "--prefix", "tp")

	h.env["TK_ACTOR"] = "someone-else"
	byBranch := strings.TrimSpace(h.ok("create", "Retry loop", "-q"))
	h.ok("start", byBranch)
	h.ok("update", byBranch, "--link", "https://github.com/example/project/pull/12")

	h.env["TK_ACTOR"] = transcriptSession
	byClaim := strings.TrimSpace(h.ok("create", "Docs", "-q"))
	h.ok("update", byClaim, "--link", "https://github.com/example/project/pull/9")

	h.contains(h.ok("sessions"), "indexed 1 of 1 transcripts")

	if out := h.ok("sessions"); strings.Contains(out, "indexed") {
		t.Errorf("an unchanged transcript was read again: %s", out)
	}

	var rows []struct {
		ID       string   `json:"id"`
		Request  string   `json:"request"`
		PRs      []string `json:"prs"`
		Calls    int      `json:"tool_calls"`
		Duration int      `json:"duration_sec"`
	}

	mustNot(t, json.Unmarshal([]byte(h.ok("sessions", "--since", "400d", "--json")), &rows))
	wantEqual(t, "sessions listed", len(rows), 1)
	wantEqual(t, "id", rows[0].ID, transcriptSession)
	wantEqual(t, "first request", rows[0].Request, "Fix the flaky retry loop and open a PR.")
	wantEqual(t, "tool calls", rows[0].Calls, 9)
	wantEqual(t, "duration", rows[0].Duration, 22)
	wantEqual(t, "PRs", len(rows[0].PRs), 2)

	var detail sessionJSON

	mustNot(t, json.Unmarshal([]byte(h.ok("session", "show", "aaaaaaaa", "--json")), &detail))
	wantEqual(t, "requests", detail.Record.Requests,
		[]string{"Fix the flaky retry loop and open a PR.", "Thanks, merge it."})
	wantEqual(t, "answers", len(detail.Record.Answers), 2)
	wantEqual(t, "branches", detail.Record.Branches, []string{"fix/retry-loop"})
	wantEqual(t, "commits", detail.Record.Commits, []string{"abc1234", "def5678"})
	wantEqual(t, "failures", detail.Record.Failures, 1)
	wantEqual(t, "retries", detail.Record.Retries, 1)
	wantEqual(t, "matched PRs", len(detail.PRs), 2)
	wantEqual(t, "first PR", detail.PRs[0].URL, "https://github.com/example/project/pull/12")
	wantEqual(t, "first PR rules", detail.PRs[0].Rules, []string{"pr-create", "branch"})
	wantEqual(t, "second PR rules", detail.PRs[1].Rules, []string{"tk-link", "url"})

	h.advance(time.Minute)
	grown := string(fixture) + `{"type":"user","message":{"content":"One more thing."}}` + "\n"
	mustNot(t, os.WriteFile(path, []byte(grown), 0o600)) //nolint:gosec // G703: path is under t.TempDir()
	h.contains(h.ok("session", "show", "aaaaaaaa"), "request 3: One more thing.")

	if _, err := h.run("session", "show", "no-such-session"); err == nil {
		t.Error("an unknown session id succeeded")
	}
}
