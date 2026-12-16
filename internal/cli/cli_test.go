package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kyleking/taime-keeper/internal/cli"
)

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "tk-test-")
	if err != nil {
		panic(err)
	}

	for _, k := range []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "CLAUDE_CODE_SESSION_ID",
		"CLAUDE_SESSION_ID", "TK_ACTOR", "TK_STOP_HOOK", "TK_STOP_NUDGE", "TK_STOP_MIN_TOOLS", "CLAUDE_ENV_FILE",
	} {
		if err := os.Unsetenv(k); err != nil {
			panic(err)
		}
	}

	for k, v := range map[string]string{
		"HOME": root, "XDG_DATA_HOME": root + "/data", "XDG_CONFIG_HOME": root + "/config",
		"GIT_CONFIG_GLOBAL": root + "/gitconfig", "GIT_CONFIG_NOSYSTEM": "1", "TK_PROJECT": "test/project",
	} {
		if err := os.Setenv(k, v); err != nil {
			panic(err)
		}
	}

	// A stub gh answers $GH_STUB_RESPONSE and fails otherwise, so no test reaches GitHub.
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		panic(err)
	}

	//nolint:gosec // G204: sh with a fixed script writing into the temp root
	stub := exec.CommandContext(context.Background(), "sh", "-c", `cat > "$1" && chmod 700 "$1"`, "sh",
		filepath.Join(bin, "gh"))
	stub.Stdin = strings.NewReader("#!/bin/sh\n[ -n \"$GH_STUB_RESPONSE\" ] || { echo 'gh: no stub' >&2; exit 1; }\n" +
		"cat \"$GH_STUB_RESPONSE\"\n")

	if out, err := stub.CombinedOutput(); err != nil {
		panic(fmt.Sprintf("writing gh stub: %v %s", err, out))
	}

	if err := os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		panic(err)
	}

	code := m.Run()

	if err := os.RemoveAll(root); err != nil && code == 0 {
		code = 1
	}

	os.Exit(code)
}

// harness drives tk in process against a fresh database and a fake clock.
type harness struct {
	t     *testing.T
	now   time.Time
	env   map[string]string
	stdin string
	dir   string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	t.Setenv("TK_DB", filepath.Join(t.TempDir(), "tk.db"))

	return &harness{
		t: t, now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		env: map[string]string{"TK_ACTOR": "sess-one", "USER": "kyle"}, dir: t.TempDir(),
	}
}

func (h *harness) run(args ...string) (string, error) {
	h.t.Helper()

	var out, errOut bytes.Buffer

	err := cli.Run(context.Background(), args, cli.Env{
		Stdin: strings.NewReader(h.stdin), Stdout: &out, Stderr: &errOut,
		Getenv: func(k string) string { return h.env[k] }, Now: func() time.Time { return h.now },
		Dir: h.dir,
	})
	if err != nil {
		return out.String() + errOut.String(), fmt.Errorf("tk %v: %w", args, err)
	}

	return out.String() + errOut.String(), nil
}

func (h *harness) ok(args ...string) string {
	h.t.Helper()

	out, err := h.run(args...)
	if err != nil {
		h.t.Fatalf("tk %v: %v\n%s", args, err, out)
	}

	return out
}

func (h *harness) contains(out string, want ...string) {
	h.t.Helper()

	for _, w := range want {
		if !strings.Contains(out, w) {
			h.t.Errorf("output missing %q:\n%s", w, out)
		}
	}
}

func (h *harness) advance(d time.Duration) { h.now = h.now.Add(d) }

func TestWorkflow(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)

	h.contains(h.ok("--help"), "Commands:", "estimate")
	h.contains(h.ok("init", "--prefix", "tp"), "prefix tp")

	m := strings.TrimSpace(h.ok("create", "MVP", "-t", "milestone", "-q"))
	a := strings.TrimSpace(h.ok("create", "Store", "--parent", m, "--active", "1h", "--basis", "guess", "-l", "db",
		"-q"))
	b := strings.TrimSpace(h.ok("create", "CLI", "-p", "P1", "--parent", m, "--blocked-by", a, "--active", "30m",
		"--wait", "2h", "-q"))
	h.contains(h.ok("create", "Docs", "--parent", m, "-d", "write docs"), "no estimate yet")

	h.contains(h.ok("ready"), a, "Docs")
	h.contains(h.ok("blocked"), b, "blocked by: "+a)

	h.contains(h.ok("start", a), "in_progress")
	h.advance(45 * time.Minute)
	h.contains(h.ok("link", a, "https://github.com/o/r/pull/7"), "pr")
	h.contains(h.ok("wait", a, "--on", "review"), "waiting:review", "ready while it waits")
	h.advance(3 * time.Hour)
	h.contains(h.ok("close", a, "--reason", "merged"), "actual 45m active vs estimate 1h00m", "3h00m wait")

	h.contains(h.ok("ready"), b)
	h.contains(h.ok("status"), "Goals", "MVP", "1/3", "More: tk status --full")
	h.contains(h.ok("status", "--full"), "MVP", "Forecast:", "Ready")

	var st map[string]any
	if err := json.Unmarshal([]byte(h.ok("status", "--json")), &st); err != nil {
		t.Fatalf("status --json: %v", err)
	}

	h.contains(h.ok("show", a), "pull/7", "history:", "closed")
	h.contains(h.ok("log", "-n", "3"), "snapshot")
	h.contains(h.ok("log", a, "--kind", "linked"), "pull/7")
	h.contains(h.ok("similar", b), a, "Calibration")
	h.contains(h.ok("calibrate"), "Store")
	h.contains(h.ok("export"), `"id":"`+a+`"`, `"links"`)
	h.contains(h.ok("export", "--events"), `"kind":"closed"`)
	h.contains(h.ok("list"), b)
	h.contains(h.ok("list", "--closed"), a)
	h.contains(h.ok("list", "--status", "closed", "--json"), a)
	h.contains(h.ok("where"), "test/project", "sess-one")
}

func TestEditing(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	x := strings.TrimSpace(h.ok("create", "X", "-q"))
	y := strings.TrimSpace(h.ok("create", "Y", "-q"))

	h.contains(h.ok("update", x, "--title", "X2", "--append-notes", "n1", "-p", "0", "-t", "bug", "--parent", y),
		"X2", "P0", "bug")
	h.contains(h.ok("estimate", x, "--active", "20m", "--basis", "small"), "est 20m")
	h.contains(h.ok("label", "add", x, "a", "b"), "#a #b")
	h.contains(h.ok("label", "rm", x, "a"), "#b")
	h.contains(h.ok("dep", "add", x, y, "--type", "related"), "related")
	h.contains(h.ok("dep", "rm", x, y), "removed")
	h.contains(h.ok("comment", x, "looks", "good"), "commented")
	h.contains(h.ok("defer", x), "deferred")
	h.contains(h.ok("open", x), "open")
	h.contains(h.ok("close", x), "closed")
	h.contains(h.ok("reopen", x), "open")
	h.contains(h.ok("show", x, "--json"), `"title": "X2"`, "looks good")

	for _, bad := range [][]string{
		{"nope"},
		{"create"},
		{"create", "x", "-t", "nope"},
		{"create", "x", "-p", "9"},
		{"create", "x", "--active", "soon"},
		{"estimate", x},
		{"dep", "zap", x, y},
		{"label", "zap", x, "a"},
		{"show", "missing"},
		{"answer", "abc", "x"},
		{"hook"},
		{"hook", "nope"},
	} {
		if _, err := h.run(bad...); err == nil {
			t.Errorf("tk %v succeeded", bad)
		}
	}
}

func TestQuestionsAndHooks(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	envFile := filepath.Join(t.TempDir(), "env")
	h.env["CLAUDE_ENV_FILE"] = envFile

	// No plan yet: the briefing says so.
	h.stdin = `{"session_id":"sess-one","source":"startup"}`
	h.contains(h.ok("hook", "session-start"), "No plan yet")

	//nolint:gosec // G304: envFile is under t.TempDir()
	if b, err := os.ReadFile(envFile); err != nil || !strings.Contains(string(b), `TK_ACTOR="sess-one"`) {
		t.Errorf("env file %q", b)
	}

	g := strings.TrimSpace(h.ok("create", "Goal", "--active", "1h", "-q"))
	h.ok("start", g)

	h.contains(h.ok("ask", g, "Which", "DB?", "--park"), "queued question #1")
	h.contains(h.ok("questions"), "Which DB?")
	h.env["TK_ACTOR"] = "user:kyle"
	h.contains(h.ok("answer", "1", "SQLite"), "answered #1")
	h.env["TK_ACTOR"] = "sess-one"
	h.contains(h.ok("questions", "--all"), "-> SQLite")

	// The answer is delivered once, on the next prompt.
	h.stdin = `{"session_id":"sess-one"}`
	h.contains(h.ok("hook", "user-prompt"), "additionalContext", "SQLite")

	if out := h.ok("hook", "user-prompt"); strings.Contains(out, "SQLite") {
		t.Errorf("answer delivered twice: %s", out)
	}

	h.ok("start", g)

	// A PR created through Bash is linked to the in-progress issue.
	h.stdin = `{"session_id":"sess-one","tool_name":"Bash","tool_input":{"command":"gh pr create --fill"},` +
		`"tool_response":{"stdout":"https://github.com/o/r/pull/42\n"}}`
	h.contains(h.ok("hook", "post-tool"), "linked pr https://github.com/o/r/pull/42 to "+g, "tk wait")
	h.contains(h.ok("show", g), "pull/42")

	h.contains(h.ok("sessions"), "sess-one", "active")
	h.contains(h.ok("prime"), "taime-keeper", "tk ready", g)

	h.stdin = `{"session_id":"sess-one","source":"resume"}`
	h.contains(h.ok("hook", "session-start"), "hookSpecificOutput", "In progress")
}

func TestPRLinksToIssueClaimedInCallerWorktree(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	dirA, dirB, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()

	claim := func(dir string) string {
		h.dir = dir
		id := strings.TrimSpace(h.ok("create", "Goal in "+filepath.Base(dir), "--active", "1h", "-q"))
		h.ok("start", id)

		return id
	}
	a, b := claim(dirA), claim(dirB)
	h.dir = h.t.TempDir()

	post := func(cwd, command, url string) string {
		h.stdin = fmt.Sprintf(`{"session_id":"sess-one","cwd":%q,"tool_name":"Bash",`+
			`"tool_input":{"command":%q},"tool_response":{"stdout":%q}}`, cwd, command, url)

		return h.ok("hook", "post-tool")
	}

	h.contains(post(dirB, "gh pr create --fill", "https://github.com/o/r/pull/1"), "linked pr", "to "+b)
	h.contains(post(dirA, "gh pr create --fill", "https://github.com/o/r/pull/2"), "linked pr", "to "+a)
	h.contains(post(elsewhere, "gh pr create --fill", "https://github.com/o/r/pull/3"), "nothing linked")

	merge := post(dirA, "gh api repos/o/r/pulls/9/merge-async -X PUT", "https://github.com/o/r/pull/9")
	if strings.Contains(merge, "taime-keeper") {
		t.Errorf("merge treated as PR creation: %s", merge)
	}

	h.contains(h.ok("show", a), "pull/2")
	h.contains(h.ok("show", b), "pull/1")
}

func TestStopHook(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	h.ok("create", "Goal", "-q")
	h.env["TK_STOP_MIN_TOOLS"] = "2"

	h.stdin = `{"session_id":"sess-two"}`
	h.ok("hook", "user-prompt")

	h.stdin = `{"session_id":"sess-two","tool_name":"Edit"}`
	h.ok("hook", "post-tool")
	h.ok("hook", "post-tool")

	h.contains(h.ok("hook", "stop"), `"decision": "block"`, "recorded nothing in tk")

	h.stdin = `{"session_id":"sess-two","stop_hook_active":true}`
	if out := h.ok("hook", "stop"); out != "" {
		t.Errorf("blocked twice: %s", out)
	}

	// Recording anything as this session satisfies the hook.
	h.advance(time.Minute)
	h.env["TK_ACTOR"] = "sess-two"
	h.ok("comment", strings.Fields(h.ok("list"))[0], "progress")

	h.stdin = `{"session_id":"sess-two"}`
	if out := h.ok("hook", "stop"); strings.Contains(out, "block") {
		t.Errorf("blocked after progress: %s", out)
	}

	h.env["TK_STOP_NUDGE"] = "1"
	h.contains(h.ok("hook", "stop"), "nothing in progress but work is ready")

	h.env["TK_STOP_HOOK"] = "off"
	if out := h.ok("hook", "stop"); out != "" {
		t.Errorf("disabled hook printed %s", out)
	}

	h.contains(h.ok("hook", "session-end"), "")
	h.contains(h.ok("sessions", "--json"), `"ended_at"`)
}

func TestIDsAreShortAndPrefixed(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	h.ok("init", "--prefix", "zz")

	id := strings.TrimSpace(h.ok("create", "x", "-q"))
	if !regexp.MustCompile(`^zz-[0-9a-z]{4}$`).MatchString(id) {
		t.Errorf("id %q", id)
	}

	// A bare suffix resolves within the project.
	h.contains(h.ok("show", strings.TrimPrefix(id, "zz-")), id)

	if _, err := h.run("show", "zz"); !errors.Is(err, err) || err == nil {
		t.Error("ambiguous/missing ref accepted")
	}
}

func TestStopHook_NoPlan(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	h.env["TK_STOP_NOPLAN_MIN_TOOLS"] = "3"
	h.stdin = `{"session_id":"sess-three"}`
	h.ok("hook", "user-prompt")

	h.stdin = `{"session_id":"sess-three","tool_name":"Write"}`

	for range 2 {
		h.ok("hook", "post-tool")
	}

	if out := h.ok("hook", "stop"); out != "" {
		t.Errorf("a short planless turn was blocked: %s", out)
	}

	h.ok("hook", "post-tool")
	h.contains(h.ok("hook", "stop"), `"decision": "block"`, "no tk plan for this project")

	// Recording the work satisfies it.
	h.advance(time.Minute)
	h.env["TK_ACTOR"] = "sess-three"
	h.ok("create", "Did the thing", "--active", "10m", "-q")

	if out := h.ok("hook", "stop"); strings.Contains(out, "block") {
		t.Errorf("blocked after recording: %s", out)
	}
}

func TestCoordinatorBetaDefects(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)

	a := strings.TrimSpace(h.ok("create", "Repo A", "--priority", "0", "--active", "1h", "-q"))
	b := strings.TrimSpace(h.ok("create", "Repo B", "--active", "1h", "-q"))
	c := strings.TrimSpace(h.ok("create", "Repo C", "--active", "1h", "-q"))
	h.contains(h.ok("show", a), "P0")

	h.dir = t.TempDir()
	h.ok("start", a)
	h.contains(h.ok("status", "--json"), `"slots": 1`)

	h.dir = t.TempDir()
	h.ok("start", b)
	h.dir = t.TempDir()
	h.ok("start", c)
	h.contains(h.ok("status", "--json"), `"slots": 3`)
	h.contains(h.ok("status", "--slots", "2", "--json"), `"slots": 2`)

	out, err := h.run("create", "x", "--nope")
	if err == nil {
		t.Fatal("unknown flag succeeded")
	}

	h.contains(err.Error(), "flag provided but not defined", "run tk create -h")

	if strings.Contains(out, "Usage:") {
		t.Errorf("flag error printed full usage:\n%s", out)
	}

	help, _ := h.run("create", "-h") //nolint:errcheck // -h exits with a usage error by design
	h.contains(help, "Usage: tk create", "-priority")
}

// coordinator starts a session holding one goal and returns the goal's id.
func coordinator(t *testing.T) (*harness, string) {
	t.Helper()

	h := newHarness(t)
	goal := strings.TrimSpace(h.ok("create", "Goal", "--active", "1h", "-q"))

	h.stdin = `{"session_id":"coord","source":"startup"}`
	h.ok("hook", "session-start")

	return h, goal
}

func TestStopHook_IgnoresTurnsThatOnlyWaitOrRelay(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h, _ := coordinator(t)
	h.env["TK_STOP_MIN_TOOLS"] = "2"
	h.stdin = `{"session_id":"coord"}`
	h.ok("hook", "user-prompt")

	for _, call := range []string{
		`"tool_name":"Read"`,
		`"tool_name":"Bash","tool_input":{"command":"sleep 60"}`,
		`"tool_name":"Bash","tool_input":{"command":"gh pr view 3"}`,
	} {
		h.stdin = `{"session_id":"coord",` + call + `}`
		h.ok("hook", "post-tool")
	}

	h.stdin = `{"session_id":"coord"}`
	if out := h.ok("hook", "stop"); out != "" {
		t.Errorf("blocked a turn with no edits: %s", out)
	}

	h.stdin = `{"session_id":"coord","tool_name":"Bash","tool_input":{"command":"git commit -m x"}}`
	h.ok("hook", "post-tool")
	h.stdin = `{"session_id":"coord","tool_name":"Edit"}`
	h.ok("hook", "post-tool")

	h.stdin = `{"session_id":"coord"}`
	h.contains(h.ok("hook", "stop"), `"decision": "block"`, "2 edits or commits")
}

func TestAnswersNameWhoGaveThem(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h, goal := coordinator(t)
	h.ok("ask", goal, "Which", "DB?")
	h.ok("ask", goal, "Which", "port?")
	h.env["TK_ACTOR"] = "9f2c4a7e-1111-2222-3333-444455556666"
	h.ok("answer", "1", "SQLite")
	h.env["TK_ACTOR"] = "user:kyle"
	h.ok("answer", "2", "8080")

	h.stdin = `{"session_id":"sess-one"}`
	out := h.ok("hook", "user-prompt")
	h.contains(out, "A (from agent 9f2c4a7e): SQLite", "A (from the user): 8080")

	if strings.Contains(out, "the user answered") {
		t.Errorf("an agent's answer reads as the user's: %s", out)
	}
}

func TestHooks_SessionKeepsItsProjectAfterCdIntoANestedRepository(t *testing.T) {
	h, _ := coordinator(t)
	h.env["TK_STOP_MIN_TOOLS"] = "1"
	h.env["TK_STOP_NOPLAN_MIN_TOOLS"] = "1"
	h.advance(time.Minute)
	t.Setenv("TK_PROJECT", "nested/repo")

	nested := t.TempDir()
	h.stdin = `{"session_id":"coord","cwd":"` + nested + `"}`
	h.ok("hook", "user-prompt")

	h.stdin = `{"session_id":"coord","cwd":"` + nested + `","tool_name":"Edit"}`
	h.ok("hook", "post-tool")

	h.stdin = `{"session_id":"coord","cwd":"` + nested + `"}`
	out := h.ok("hook", "stop")
	h.contains(out, "recorded nothing in tk")

	if strings.Contains(out, "no tk plan") {
		t.Errorf("hook read the nested repository's empty plan: %s", out)
	}
}

func TestStatus_ReleasesClaimsHeldByFinishedWork(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h, goal := coordinator(t)
	h.env["TK_ACTOR"] = "worker"
	h.ok("start", goal)

	h.env["TK_ACTOR"] = "coord"
	out := h.ok("status")
	h.contains(out, "1 in progress")

	if strings.Contains(out, "Released stale claims") {
		t.Errorf("fresh claim released: %s", out)
	}

	h.advance(time.Hour)
	out = h.ok("status", "--full")
	h.contains(out, "Released stale claims", "no activity for 1h", "0 in progress")

	h.env["TK_ACTOR"] = "worker"
	h.ok("start", goal)
	h.stdin = `{"session_id":"worker"}`
	h.ok("hook", "session-start")
	h.ok("hook", "session-end")

	h.env["TK_ACTOR"] = "coord"
	h.contains(h.ok("status", "--full"), "session ended")
}

func TestStatus_GoalsLeadWithDueDatesRiskAndMergedPRs(t *testing.T) {
	h := newHarness(t)
	h.now = time.Date(2026, 12, 16, 15, 0, 0, 0, time.Local) //nolint:gosmopolitan // due days are local

	late := strings.TrimSpace(h.ok("create", "Late goal", "-t", "milestone", "--due", "2026-12-15", "-q"))
	empty := strings.TrimSpace(h.ok("create", "Empty goal", "-t", "milestone", "--due", "fri", "-q"))
	tight := strings.TrimSpace(h.ok("create", "Tight goal", "-t", "milestone", "-p", "0", "-q"))
	h.contains(h.ok("update", tight, "--due", "wed"), "due Wed Dec 16")
	h.ok("create", "Big work", "--parent", tight, "--active", "20h", "-q")
	h.ok("create", "Late work", "--parent", late, "--active", "1h", "-q")

	merged := strings.TrimSpace(h.ok("create", "Merged", "--parent", late, "--active", "5m", "-q"))
	open := strings.TrimSpace(h.ok("create", "Still open", "--parent", late, "--active", "5m", "-q"))
	h.ok("link", merged, "https://github.com/o/r/pull/1")
	h.ok("link", open, "https://github.com/o/r/pull/1")
	h.ok("link", open, "https://github.com/o/r/pull/2")
	h.ok("wait", merged, open, "--on", "review")

	resp := filepath.Join(t.TempDir(), "gh.json")
	if err := os.WriteFile(resp, []byte(`{"data":{"p0":{"issueOrPullRequest":{"state":"MERGED"}},`+
		`"p1":{"issueOrPullRequest":{"state":"OPEN"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GH_STUB_RESPONSE", resp)

	out := h.ok("status")
	lines := strings.Split(out, "\n")
	h.contains(strings.Join(lines[1:4], "\n"), "LATE", late, "NO WORK TRACKED", empty, "AT RISK", tight)
	h.contains(out, "Goals", "due Fri Dec 18", "no work tracked", "Closed 1 waiting issue(s)")

	_, goals, _ := strings.Cut(out, "Goals")
	if strings.Index(goals, "Tight goal") > strings.Index(goals, "Late goal") {
		t.Errorf("goals not in priority order:\n%s", out)
	}

	h.contains(h.ok("show", merged, "--json"), `"status": "closed"`, `"wait_on": "review"`, "o/r#1")
	h.contains(h.ok("show", open), "waiting")
	h.contains(h.ok("update", empty, "--due", "none"), empty)

	if _, err := h.run("update", empty, "--due", "someday"); err == nil {
		t.Error("bad due date accepted")
	}
}

// ghStub makes the gh stub answer body for the rest of the test.
func ghStub(t *testing.T, body string) {
	t.Helper()

	resp := filepath.Join(t.TempDir(), "gh.json")
	if err := os.WriteFile(resp, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GH_STUB_RESPONSE", resp)
}

func (h *harness) excludes(out string, unwanted ...string) {
	h.t.Helper()

	for _, u := range unwanted {
		if strings.Contains(out, u) {
			h.t.Errorf("output has %q:\n%s", u, out)
		}
	}
}

func TestFollowupsAndDefer_ReopenWhenTheirTriggerFires(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	h.now = time.Date(2026, 12, 16, 15, 0, 0, 0, time.Local) //nolint:gosmopolitan // trigger days are local

	goal := strings.TrimSpace(h.ok("create", "Tune alarms", "--active", "1h", "-q"))
	rollout := strings.TrimSpace(h.ok("create", "Roll out mute windows", "--active", "1h", "-q"))
	byDate := strings.TrimSpace(h.ok("followup", goal, "Revisit the near-miss 24h window", "--until", "fri", "-q"))
	byPR := strings.TrimSpace(h.ok("followup", goal, "Mark irm#21812 after the reboot", "--until", "o/r#5", "-q"))
	byIssue := strings.TrimSpace(h.ok("followup", "Delete PRE_MUTE_WINDOWS", "--until", rollout, "-q"))
	now := strings.TrimSpace(h.ok("followup", "https://github.com/o/r/pull/3", "Kyle: rotate the key", "-q"))

	list := h.ok("followup")
	h.contains(list, now, "until Fri Dec 18", "until o/r#5 merges or closes", "until "+rollout+" closes",
		"(from "+goal+")")
	h.excludes(h.ok("ready"), byDate, byPR, byIssue)
	h.contains(h.ok("ready"), now)
	h.contains(h.ok("show", now), "pull/3")
	h.contains(h.ok("status"), "Follow-ups: 1 due · "+now+" · 3 deferred")
	h.contains(h.ok("status", "--json"), `"open_leaves": 2`, `"unestimated": 0`)

	h.advance(42 * time.Hour)
	h.contains(h.ok("ready"), byDate)
	h.ok("close", rollout)
	h.contains(h.ok("ready"), byIssue)
	h.excludes(h.ok("ready"), byPR)

	ghStub(t, `{"data":{"p0":{"issueOrPullRequest":{"state":"MERGED"}}}}`)
	h.contains(h.ok("status"), "Reopened 1 deferred issue(s)")
	h.contains(h.ok("show", byPR), "o/r#5 merged")

	h.ok("update", now, "-t", "chore")
	h.ok("close", byDate, "--reason", "dropped: enough data")
	h.excludes(h.ok("followup"), now, byDate)

	h.contains(h.ok("defer", goal, "--until", "3d", "--note", "waiting on data"), "deferred", "until Mon Dec 21 09:00")
	h.contains(h.ok("show", goal, "--json"), `"until": "at:`)
	h.excludes(h.ok("open", goal), "until")

	for _, bad := range [][]string{
		{"followup", "x", "--until", "whenever"},
		{"defer", goal, "--until", "whenever"},
	} {
		if _, err := h.run(bad...); err == nil {
			t.Errorf("tk %v succeeded", bad)
		}
	}
}

func TestHandoff_ShownToTheNextSessionThatStartsIt(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	goal := strings.TrimSpace(h.ok("create", "Parser", "--active", "1h", "-q"))
	h.ok("start", goal)

	h.contains(h.ok("handoff", goal, "--state", "tokenizer done, tz test red", "--next", "fix the tz test",
		"--question", "keep UTC, or local?", "--link", "https://github.com/o/r/pull/9"), "handed off", goal, "open")

	h.stdin = `{"session_id":"sess-two","source":"startup"}`
	h.contains(h.ok("hook", "session-start"), "Handoffs from earlier sessions", "fix the tz test", "pull/9")

	h.env["TK_ACTOR"] = "sess-two"
	h.contains(h.ok("start", goal), "handoff from sess-one", "state: tokenizer done", "next:  fix the tz test",
		"open:  keep UTC, or local?", "pr:    https://github.com/o/r/pull/9")

	h.stdin = `{"session_id":"sess-two","source":"compact"}`
	h.contains(h.ok("hook", "session-start"), "Handoffs from earlier sessions", "fix the tz test")
	h.contains(h.ok("show", goal), "handoff from sess-one")

	if _, err := h.run("handoff", goal, "--question", "only a question"); err == nil {
		t.Error("handoff with no state or next step accepted")
	}
}
