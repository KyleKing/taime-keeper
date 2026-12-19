package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/kyleking/taime-keeper/internal/project"
	"github.com/kyleking/taime-keeper/internal/report"
	"github.com/kyleking/taime-keeper/internal/store"
)

// hookInput is the subset of Claude Code's hook JSON tk reads.
type hookInput struct {
	SessionID      string          `json:"session_id"`
	Cwd            string          `json:"cwd"`
	HookEventName  string          `json:"hook_event_name"`
	Source         string          `json:"source"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	ToolResponse   json.RawMessage `json:"tool_response"`
	StopHookActive bool            `json:"stop_hook_active"`
}

// cmdHook handles a Claude Code hook. Hooks must never break the session, so
// failures are reported on stderr and the exit status stays 0.
func cmdHook(ctx context.Context, a *app, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: tk hook session-start|user-prompt|post-tool|stop|session-end", ErrUsage)
	}

	var in hookInput

	raw, _ := io.ReadAll(io.LimitReader(a.env.Stdin, 8<<20)) //nolint:errcheck,mnd // partial input is fine
	_ = json.Unmarshal(raw, &in)                             //nolint:errcheck // tolerate unknown shapes

	if in.SessionID == "" {
		in.SessionID = a.actor
	}

	a.actor = in.SessionID

	if in.Cwd != "" && in.Cwd != a.env.Dir {
		a.proj = project.Detect(ctx, in.Cwd, a.workspaces)
	}

	a.keepSessionProject(ctx)

	if p, err := a.st.EnsureProject(ctx, a.proj.Key, a.proj.Prefix, false); err == nil {
		a.proj.Prefix = p.Prefix
	}

	handlers := map[string]func(context.Context, *hookInput) error{
		"session-start": a.hookSessionStart,
		"user-prompt":   a.hookUserPrompt,
		"post-tool":     a.hookPostTool,
		"stop":          a.hookStop,
		"session-end":   a.hookSessionEnd,
	}

	h, ok := handlers[args[0]]
	if !ok {
		return fmt.Errorf("%w: unknown hook %q", ErrUsage, args[0])
	}

	if err := h(ctx, &in); err != nil {
		fmt.Fprintf(a.env.Stderr, "tk hook %s: %v\n", args[0], err) //nolint:errcheck // best effort
	}

	return nil
}

// keepSessionProject pins a known session to the project it started in, so a
// cd into a nested repository does not move its plan.
func (a *app) keepSessionProject(ctx context.Context) {
	if sess, err := a.st.GetSession(ctx, a.actor); err == nil && sess.Project != "" {
		a.proj.Key, a.proj.Prefix = sess.Project, project.DefaultPrefix(sess.Project)
	}
}

func (a *app) emitContext(event, text string) error {
	if strings.TrimSpace(text) == "" {
		return nil
	}

	const limit = 9500 // Claude Code caps additionalContext at 10,000 characters
	if len(text) > limit {
		text = text[:limit] + "\n…(truncated; run tk status)"
	}

	return a.json(map[string]any{
		"hookSpecificOutput": map[string]any{"hookEventName": event, "additionalContext": text},
	})
}

func (a *app) touch(ctx context.Context) (bool, error) {
	return a.st.TouchSession(ctx, store.Session{ //nolint:wrapcheck // store errors carry context
		ID: a.actor, Project: a.proj.Key, Worktree: a.proj.Worktree, Branch: a.proj.Branch,
	})
}

func (a *app) hookSessionStart(ctx context.Context, in *hookInput) error {
	created, err := a.touch(ctx)
	if err != nil {
		return err
	}

	if created || in.Source == "startup" {
		_ = a.st.RecordEvent(ctx, store.Event{ //nolint:errcheck // history is best effort in hooks
			Project: a.proj.Key, Actor: a.actor, Kind: "session_start", NewValue: in.Source,
			Data: map[string]any{keyWorktree: a.proj.Worktree, keyBranch: a.proj.Branch},
		})
		a.snapshot(ctx, "session_start")
	}

	// Let `tk` commands the agent runs attribute themselves to this session.
	const envFilePerm = 0o600 // owner-only, like other session state
	if path := a.env.Getenv("CLAUDE_ENV_FILE"); path != "" {
		//nolint:gosec // G304: CLAUDE_ENV_FILE is the path Claude Code hands the hook to write into
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, envFilePerm); err == nil {
			fmt.Fprintf(f, "export TK_ACTOR=%s\n", strconv.Quote(a.actor)) //nolint:errcheck // best effort
			_ = f.Close()                                                  //nolint:errcheck // best effort
		}
	}

	merged, woken := a.reconcile(ctx, true)

	brief, err := a.prime(ctx, merged, woken)
	if err != nil {
		return err
	}

	return a.emitContext("SessionStart", brief)
}

func (a *app) hookUserPrompt(ctx context.Context, _ *hookInput) error {
	if _, err := a.touch(ctx); err != nil {
		return err
	}

	if err := a.st.SessionPrompt(ctx, a.actor); err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	return a.emitContext("UserPromptSubmit", a.deliverAnswers(ctx))
}

// answerer names who gave an answer, so an agent's own answer does not read as
// user input.
func answerer(by string) string {
	if by == "user" || strings.HasPrefix(by, "user:") {
		return "the user"
	}

	return "agent " + shortActor(by)
}

// deliverAnswers renders answered questions this session should see and marks
// them delivered: its own, and orphans whose asker is no longer live.
func (a *app) deliverAnswers(ctx context.Context) string {
	qs, err := a.st.Questions(ctx, store.QuestionFilter{Project: a.proj.Key, Undelivered: true})
	if err != nil || len(qs) == 0 {
		return ""
	}

	var (
		b   strings.Builder
		ids []int64
	)

	for k := range qs {
		q := &qs[k]
		if q.AskedBy != a.actor {
			if asker, err := a.st.GetSession(ctx, q.AskedBy); err == nil && asker.EndedAt == nil &&
				a.now().Sub(asker.LastSeen) < a.lease() {
				continue
			}
		}

		if b.Len() == 0 {
			b.WriteString("taime-keeper: answers to queued questions:\n")
		}

		fmt.Fprintf(&b, "- #%d %s Q: %s\n  A (from %s): %s\n", q.ID, q.IssueID, q.Question, answerer(q.AnsweredBy),
			q.Answer)
		ids = append(ids, q.ID)
	}

	if len(ids) == 0 {
		return ""
	}

	_ = a.st.MarkDelivered(ctx, ids) //nolint:errcheck // worst case it is delivered twice

	return b.String()
}

var prCreateRE = regexp.MustCompile(`\bgh\s+pr\s+create\b|` +
	`\bgh\s+api\b[^|;&]*/pulls["'\s]*(?:-[fF]\b|--(?:field|raw-field|input)\b|(?:-X|--method)[=\s]*POST\b)`)

var linkRules = []struct {
	re   *regexp.Regexp
	tool func(name, input string) bool
	kind string
}{
	{
		regexp.MustCompile(`https://github\.com/[\w.-]+/[\w.-]+/pull/\d+`),
		func(name, input string) bool { return name == "Bash" && prCreateRE.MatchString(input) },
		"pr",
	},
	{
		regexp.MustCompile(`https://claude\.ai/[\w./?=&-]+`),
		func(name, _ string) bool { return strings.Contains(name, "publish") },
		"artifact",
	},
}

func (a *app) hookPostTool(ctx context.Context, in *hookInput) error {
	if _, err := a.touch(ctx); err != nil {
		return err
	}

	if err := a.st.SessionToolCall(ctx, a.actor, changesWork(in)); err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	var notes []string

	for _, rule := range linkRules {
		if !rule.tool(in.ToolName, string(in.ToolInput)) {
			continue
		}

		for _, url := range uniq(rule.re.FindAllString(string(in.ToolResponse), -1)) {
			notes = append(notes, a.autoLink(ctx, rule.kind, url))
		}
	}

	if ans := a.deliverAnswers(ctx); ans != "" {
		notes = append(notes, ans)
	}

	return a.emitContext("PostToolUse", strings.Join(notes, "\n"))
}

var (
	editTools = map[string]bool{"Edit": true, "MultiEdit": true, "NotebookEdit": true, "Write": true}
	workRE    = regexp.MustCompile(`\b(?:git|jj)\s+(?:commit|push|merge|rebase|describe)\b|\bjj\s+git\s+push\b|` +
		`\bgh\s+pr\s+(?:create|edit|merge|ready)\b`)
)

// changesWork reports whether a tool call edited files or touched commits or
// PRs, as opposed to reading, waiting, or relaying.
func changesWork(in *hookInput) bool {
	if editTools[in.ToolName] {
		return true
	}

	cmd := string(in.ToolInput)

	return in.ToolName == "Bash" && (workRE.MatchString(cmd) || prCreateRE.MatchString(cmd))
}

func (a *app) autoLink(ctx context.Context, kind, url string) string {
	claimed, _ := a.st.ListIssues(ctx, store.Filter{ //nolint:errcheck // treated as none
		Project: a.proj.Key, Assignee: a.actor, Statuses: []store.Status{store.StatusInProgress},
	})

	var here []*store.Issue

	for k := range claimed {
		if claimed[k].Worktree == a.proj.Worktree {
			here = append(here, &claimed[k])
		}
	}

	if len(here) != 1 {
		return fmt.Sprintf("taime-keeper: saw %s %s but %d in-progress issues are claimed in %s; "+
			"nothing linked, run `tk update <id> --link %s`.", kind, url, len(here), a.proj.Worktree, url)
	}

	target := here[0]

	added, err := a.st.AddLink(ctx, a.actor, target.ID, store.Link{Kind: kind, URL: url})
	if err != nil || !added {
		return ""
	}

	msg := fmt.Sprintf("taime-keeper: linked %s %s to %s.", kind, url, target.ID)
	if kind == "pr" {
		msg += fmt.Sprintf(" If it now waits on review or CI, run `tk wait %s --on review` and take the next item "+
			"from `tk list --ready` instead of idling.", target.ID)
	}

	return msg
}

func uniq(v []string) []string {
	seen := map[string]bool{}

	var out []string

	for _, s := range v {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}

	return out
}

// stopMinTools is how many work calls (edits, commits, PRs) a turn needs before the Stop hook
// expects the plan to have been touched.
const stopMinTools = 5

// stopNoPlanMinTools is how many work calls a turn in a project with no open
// plan needs before the Stop hook asks for the work to be recorded. Higher
// than stopMinTools so quick one-off tasks are left alone.
const stopNoPlanMinTools = 10

func envInt(getenv func(string) string, key string, def int) int {
	if v, err := strconv.Atoi(getenv(key)); err == nil {
		return v
	}

	return def
}

// noPlanReason asks a session that did substantial work with no plan to
// record it, so planless sessions still show up in tk status and history.
func (a *app) noPlanReason(ctx context.Context, sess *store.Session, minTools int) string {
	if sess.WorkCalls < minTools {
		return ""
	}

	n, err := a.st.CountEventsSince(ctx, a.actor, *sess.LastPromptAt)
	if err != nil || n > 0 {
		return ""
	}

	return fmt.Sprintf("taime-keeper: this turn made %d edits or commits with no tk plan for this project. Before "+
		"stopping, record the work so the user can see it: create a goal per deliverable with an estimate "+
		"(tk create \"...\" --active <m> --basis \"...\" -q), close finished ones (tk close <id> --reason \"...\"), "+
		"link any PR (tk update <id> --link <url>), and leave remaining work open. Set TK_STOP_HOOK=off to disable.",
		sess.WorkCalls)
}

func (a *app) hookStop(ctx context.Context, in *hookInput) error {
	if _, err := a.touch(ctx); err != nil {
		return err
	}

	if in.StopHookActive || a.env.Getenv("TK_STOP_HOOK") == "off" {
		return nil
	}

	sess, err := a.st.GetSession(ctx, a.actor)
	if err != nil || sess.LastPromptAt == nil {
		return nil //nolint:nilerr // an unknown session is not tk's to police
	}

	open, err := a.st.ListIssues(ctx, store.Filter{Project: a.proj.Key, Statuses: []store.Status{
		store.StatusOpen, store.StatusInProgress, store.StatusWaiting,
	}})
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	var reason string
	if len(open) == 0 {
		reason = a.noPlanReason(ctx, &sess, envInt(a.env.Getenv, "TK_STOP_NOPLAN_MIN_TOOLS", stopNoPlanMinTools))
	} else {
		reason = a.stopReason(ctx, &sess, envInt(a.env.Getenv, "TK_STOP_MIN_TOOLS", stopMinTools))
	}

	if reason != "" {
		return a.json(map[string]any{"decision": "block", "reason": reason})
	}

	return nil
}

func (a *app) stopReason(ctx context.Context, sess *store.Session, minTools int) string {
	mine, _ := a.st.ListIssues(ctx, store.Filter{ //nolint:errcheck // treated as none
		Project: a.proj.Key, Assignee: a.actor, Statuses: []store.Status{store.StatusInProgress},
	})

	if sess.WorkCalls >= minTools {
		n, err := a.st.CountEventsSince(ctx, a.actor, *sess.LastPromptAt)
		if err == nil && n == 0 {
			ids := make([]string, 0, len(mine))
			for k := range mine {
				ids = append(ids, mine[k].ID)
			}

			return fmt.Sprintf("taime-keeper: this turn made %d edits or commits but recorded nothing in tk. Before "+
				"stopping, update the plan: close finished work (tk close <id> --reason ...), park work that waits "+
				"(tk wait <id> --on review|ci|human), log progress (tk update <id> --comment ...), or file discovered "+
				"work (tk create ... --parent <id>). Your in-progress issues: %s. Set TK_STOP_HOOK=off to disable.",
				sess.WorkCalls, strings.Join(ids, ", "))
		}
	}

	if a.env.Getenv("TK_STOP_NUDGE") == "1" && len(mine) == 0 {
		g, err := a.graph(ctx, false)
		if err == nil {
			if ready := g.Ready(); len(ready) > 0 {
				return "taime-keeper: you have nothing in progress but work is ready: " + a.line(&ready[0]) +
					". Claim it with `tk start " + ready[0].ID + "`, or explain why you are stopping."
			}
		}
	}

	return ""
}

func (a *app) hookSessionEnd(ctx context.Context, in *hookInput) error {
	if err := a.st.EndSession(ctx, a.actor); err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	return a.st.RecordEvent(ctx, store.Event{ //nolint:wrapcheck // store errors carry context
		Project: a.proj.Key, Actor: a.actor, Kind: "session_end", NewValue: in.Source,
	})
}

func cmdPrime(ctx context.Context, a *app, args []string) error {
	fs := a.flags("prime", "")
	if _, err := parse(fs, args); err != nil {
		return err
	}

	merged, woken := a.reconcile(ctx, false)

	brief, err := a.prime(ctx, merged, woken)
	if err != nil {
		return err
	}

	a.printf("%s", brief)

	return nil
}

const noPlanBrief = `No plan yet for this project. If the request needs more than ~3 steps or ~30 minutes,
create the plan FIRST, before editing files: one milestone, then a goal per deliverable with an estimate, e.g.
  tk create "Ship X" -t milestone -q
  tk create "Parser" --parent <milestone> --active 20m --basis "small, stdlib only" -q
then tk start <goal> as you begin each one. Skip tk for one-off questions and tiny edits.

`

const primeRules = `This project tracks agent work in taime-keeper (tk); keep it current, the user reads it to see
progress, ETA, and what is waiting. Rules:
- Pick work with tk next: open PRs come before new work. Claim with tk start <id|repo#N> before editing.
- New goals/checkpoints get an estimate: run tk show <id> --similar, then
  tk update <id> --active <agent/machine time> --wait <review/CI/human time> --basis "like X but ..."
- Parked on review, CI, a human, or CPU? tk wait <id> --on review|ci|human|resource, then take the
  next ready item instead of idling. Questions that need not block: tk ask <id> "..." and continue.
- Finish with tk close <id> --reason "..."; link PRs/artifacts with tk update <id> --link <url>. tk status
  and session start close claimed and waiting issues whose linked PRs all merged.
- Goals with a deadline get one: tk update <id> --due fri (or YYYY-MM-DD). Late and at-risk ones lead
  tk status; say so to the user and re-plan rather than letting the date slip silently.
- File discovered work: tk create "..." --parent <goal> (--blocked-by <id> when ordered). One call
  makes, estimates, and claims it: tk create "..." --parent <goal> --active 20m --wait 1h --basis "..." --start -q
- Something to do later, not now: tk create "..." -t followup --from <id> --until <day|PR|issue>; it
  returns to tk list --ready when that fires. Set an issue aside the same way:
  tk update <id> --status deferred --until ... --note "why".
- Stopping or compacting with work unfinished: tk handoff <id> --state "..." --next "..."
  [--question "..."] [--link <url>]. The next session that starts it reads it. A claim whose session
  goes quiet for TK_LEASE (30m) returns to ready with a handoff built from your last --comment.
`

// briefHandoffs is how many handoffs the SessionStart briefing shows in full.
const briefHandoffs = 3

// handoffsText writes the handoffs this session should read first: on issues it
// holds (after a compact or resume), then on ready ones.
func (a *app) handoffsText(ctx context.Context, b *strings.Builder, r *report.Report) {
	hs := r.Graph.Handoffs(a.actor)
	if len(hs) == 0 {
		return
	}

	b.WriteString("Handoffs from earlier sessions (tk start <id> shows one again)\n")

	for k := range hs {
		if k == briefHandoffs {
			fmt.Fprintf(b, "  … %d more\n", len(hs)-k)

			break
		}

		full, err := a.st.GetIssue(ctx, hs[k].ID)
		if err != nil {
			continue
		}

		fmt.Fprintf(b, "  %s\n%s", a.line(&full), handoffText(full.Handoff, full.Links, r.Generated))
	}

	b.WriteString("\n")
}

// prime renders the SessionStart briefing: the rules and the current state,
// scoped to what this session should do next.
func (a *app) prime(ctx context.Context, merged, woken map[string]string) (string, error) {
	r, err := a.report(ctx, 0)
	if err != nil {
		return "", err
	}

	r.Merged, r.Woken = merged, woken
	r.PRs = a.board(ctx, anyAge)

	var b strings.Builder

	fmt.Fprintf(&b, "# taime-keeper: %s (you are %s)\n", a.proj.Key, shortActor(a.actor))
	b.WriteString(a.checkoutWarning(ctx))

	if len(r.Graph.Issues) == 0 {
		b.WriteString(noPlanBrief)
		b.WriteString(primeRules)

		return b.String(), nil
	}

	b.WriteString(a.summaryText(r))
	b.WriteString("\n")

	a.handoffsText(ctx, &b, r)

	b.WriteString(primeRules)

	if ans := a.deliverAnswers(ctx); ans != "" {
		b.WriteString("\n" + ans)
	}

	return b.String(), nil
}
