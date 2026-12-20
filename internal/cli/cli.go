// Package cli implements the tk command line for agents and integrations:
// CRUD over the plan, views, and the Claude Code hook handlers.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/project"
	"github.com/kyleking/taime-keeper/internal/store"
)

// ErrUsage is returned for bad arguments.
var ErrUsage = errors.New("usage")

// Env is the process environment a command sees, injectable for tests.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	Now    func() time.Time
	Dir    string
	// Interactive is whether stdin and stdout are terminals, so bare tk can open the TUI.
	Interactive bool
}

// app is one invocation's state.
type app struct {
	st      *store.Store
	proj    project.Context
	rootDir string
	actor   string
	newWork string // why new work goes ahead of open PRs; see guardNewWork
	env     Env
	// workspaces are the folders registered with tk init that own every checkout under them.
	workspaces []string
	offline    bool
	force      bool
}

type command struct {
	run     func(ctx context.Context, a *app, args []string) error
	summary string
}

func commands() map[string]command {
	return map[string]command{
		"checkouts": {cmdCheckouts, "Who holds or reserved each sibling checkout; --reserve keeps agents out of one"},
		"create":    {cmdCreate, "Create a milestone, goal, checkpoint, bug, chore, or followup"},
		"update":    {cmdUpdate, "Edit an issue: fields, estimate, labels, deps, links, comment, defer or reopen"},
		"start":     {cmdStart, "Claim an issue or an open PR (repo#N) for this session and mark it in progress"},
		"wait":      {cmdWait, "Park an issue on review, ci, human, resource, or external"},
		"close":     {cmdClose, "Close an issue with a reason"},
		"show":      {cmdShow, "Show one issue; --similar for past work, --history for its events"},
		"list":      {cmdList, "List issues; --ready, --blocked, or filter by status, type, label, parent"},
		"next":      {cmdNext, "What a lane does next: open PRs to move, questions to ask, then new work"},
		"session":   {cmdSession, "Show one indexed Claude Code session: requests, answers, tool calls, failures, PRs"},
		"sessions":  {cmdSessions, "List Claude Code sessions from their transcripts; --json for the records"},
		"status":    {cmdStatus, "Goals, ETA, questions, live sessions; --full adds forecast and calibration"},
		"answer":    {cmdAnswer, "Answer a queued question by its number, or --remove one that is moot"},
		"ask":       {cmdAsk, "Queue a question for the user without blocking"},
		"handoff":   {cmdHandoff, "Leave state, next step, and open questions for the next session"},
		"export":    {cmdExport, "Write issues (or --events) as JSONL"},
		"prime":     {cmdPrime, "Print the agent briefing the SessionStart hook injects"},
		"hook":      {cmdHook, "Claude Code hook handler: hook <event> (reads JSON on stdin)"},
		"where":     {cmdWhere, "Show the database path, project key, prefix, and actor"},
		"init":      {cmdInit, "Register this repo, or this folder as a workspace for every checkout in it"},
	}
}

// Replacements for removed commands; delete once 0.6.0 ships. <id> and <rest> are
// filled from the arguments the caller typed, so the error is the command to run next.
var removed = map[string]string{
	"blocked":   "use tk list --blocked",
	"calibrate": "use tk status --full",
	"comment":   `use tk update <id> --comment "<rest>"`,
	"defer":     "use tk update <id> --status deferred [--until <when>] [--note \"...\"]",
	"dep":       "use tk update <id> --blocked-by|--related|--discovered-from|--rm-dep <id>",
	"estimate":  `use tk update <id> --active 45m --wait 2h --basis "..."`,
	"followup":  `use tk create "..." -t followup --from <id|url> [--until <when>], or tk list -t followup`,
	"label":     "use tk update <id> --label x --unlabel y",
	"link":      "use tk update <id> --link <rest>",
	"log":       "use tk show <id> --history, or tk export --events",
	"open":      "use tk update <id> --status open",
	"questions": "use tk status",
	"ready":     "use tk list --ready",
	"reopen":    "use tk update <id> --status open",
	"similar":   "use tk show <id> --similar",
}

// fillHint substitutes the first positional argument for <id> and the rest for <rest>.
func fillHint(hint string, args []string) string {
	var pos []string

	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
		}
	}

	if len(pos) > 0 {
		hint = strings.ReplaceAll(hint, "<id>", pos[0])
	}

	if len(pos) > 1 {
		hint = strings.ReplaceAll(hint, "<rest>", strings.ReplaceAll(strings.Join(pos[1:], " "), `"`, `\"`))
	}

	return hint
}

// Usage is the top-level help.
func Usage() string {
	cmds := commands()
	names := make([]string, 0, len(cmds))

	for n := range cmds {
		names = append(names, n)
	}

	sort.Strings(names)

	var b strings.Builder

	b.WriteString(`tk - plan, estimate, and track AI coding-agent work across sessions and worktrees

Usage:
  tk                        open the TUI (when run in a terminal)
  tk <command> [args] [flags]

Commands:
`)

	for _, n := range names {
		fmt.Fprintf(&b, "  %-10s %s\n", n, cmds[n].summary)
	}

	b.WriteString(`
Flags go before or after arguments. Most commands accept --json.
Run 'tk <command> -h' for a command's flags.

Environment:
  TK_DB          database path (default $XDG_DATA_HOME/taime-keeper/tk.db)
  TK_PROJECT     override the project key (default: the workspace from tk init, else the git origin)
  TK_ACTOR       who is acting (default: $CLAUDE_CODE_SESSION_ID, else user:$USER)
  TK_GOAL_SHARE  percent of the week meant for goals in tk status (default 70)
  TK_LEASE       how long a quiet session keeps its claims (default 30m)
  TK_SLOTS       least parallel agents the forecast counts on (default: live sessions or in-progress issues)
  TK_OFFLINE     set to skip GitHub queries (next, start, status, session start, and the TUI)
`)

	return b.String()
}

// Run executes one tk command.
func Run(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 && env.Interactive {
		return runTUI(ctx, env)
	}

	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, err := io.WriteString(env.Stdout, Usage())

		return err //nolint:wrapcheck // writing help has no context to add
	}

	if hint, gone := removed[args[0]]; gone {
		return fmt.Errorf("%w: tk %s was removed: %s", ErrUsage, args[0], fillHint(hint, args[1:]))
	}

	cmd, ok := commands()[args[0]]
	if !ok {
		return fmt.Errorf("%w: unknown command %q (see tk --help)", ErrUsage, args[0])
	}

	a, err := newApp(ctx, env)
	if err != nil {
		return err
	}
	defer a.st.Close() //nolint:errcheck // nothing useful to do on close failure at exit

	return cmd.run(ctx, a, args[1:])
}

func newApp(ctx context.Context, env Env) (*app, error) {
	if env.Getenv == nil {
		env.Getenv = os.Getenv
	}

	if env.Now == nil {
		env.Now = time.Now
	}

	path, err := store.DefaultPath()
	if err != nil {
		return nil, err //nolint:wrapcheck // already wrapped
	}

	st, err := store.Open(ctx, path, store.WithClock(env.Now))
	if err != nil {
		return nil, err //nolint:wrapcheck // already wrapped
	}

	workspaces, err := st.Workspaces(ctx)
	if err != nil {
		_ = st.Close() //nolint:errcheck // the workspace error is the one worth reporting

		return nil, err //nolint:wrapcheck // already wrapped
	}

	a := &app{
		env: env, st: st, proj: project.Detect(ctx, env.Dir, workspaces), actor: actorFrom(env.Getenv),
		offline: env.Getenv("TK_OFFLINE") != "", workspaces: workspaces,
	}

	p, err := st.EnsureProject(ctx, a.proj.Key, a.proj.Prefix, false)
	if err != nil {
		_ = st.Close() //nolint:errcheck // the project error is the one worth reporting

		return nil, err //nolint:wrapcheck // already wrapped
	}

	a.proj.Prefix = p.Prefix

	return a, nil
}

// humanActor is who answers in the TUI: the person, even from a shell that inherited an agent's session id.
func humanActor(getenv func(string) string) string {
	return actorFrom(func(k string) string {
		if strings.HasPrefix(k, "CLAUDE_") {
			return ""
		}

		return getenv(k)
	})
}

func actorFrom(getenv func(string) string) string {
	for _, k := range []string{"TK_ACTOR", "CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID"} {
		if v := getenv(k); v != "" {
			return v
		}
	}

	if u := getenv("USER"); u != "" {
		return "user:" + u
	}

	return "user"
}

func (a *app) now() time.Time { return a.st.Now() }

func (a *app) printf(format string, args ...any) {
	fmt.Fprintf(a.env.Stdout, format, args...) //nolint:errcheck // stdout write failures surface at exit
}

func (a *app) warnf(format string, args ...any) {
	fmt.Fprintf(a.env.Stderr, "tk: "+format+"\n", args...) //nolint:errcheck // best effort
}

func (a *app) json(v any) error {
	enc := json.NewEncoder(a.env.Stdout)
	enc.SetIndent("", "  ")

	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("writing json: %w", err)
	}

	return nil
}

// resolve maps a user-typed reference to a full issue id.
func (a *app) resolve(ctx context.Context, ref string) (string, error) {
	return a.st.ResolveID(ctx, a.proj.Key, ref) //nolint:wrapcheck // store errors carry context
}

// graph loads the project's (or every project's) issues into a plan graph.
func (a *app) graph(ctx context.Context, all bool) (*plan.Graph, error) {
	key := a.proj.Key
	if all {
		key = ""
	}

	issues, err := a.st.ListIssues(ctx, store.Filter{Project: key})
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	deps, err := a.st.Deps(ctx, key)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors carry context
	}

	return plan.NewGraph(issues, deps), nil
}

// flags builds a FlagSet that reports errors instead of exiting.
func (a *app) flags(name, usage string) *flag.FlagSet {
	fs := flag.NewFlagSet("tk "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {
		fs.SetOutput(a.env.Stderr)
		fmt.Fprintf(a.env.Stderr, "Usage: tk %s %s\n\nFlags:\n", name, usage) //nolint:errcheck // best effort
		fs.PrintDefaults()
	}

	return fs
}

// parse lets flags and positional arguments interleave, which the standard
// library's flag package does not: `tk close tk-1 --reason done`.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string

	printUsage := fs.Usage
	fs.Usage = func() {}

	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				printUsage()

				return nil, fmt.Errorf("%w: %w", ErrUsage, err)
			}

			return nil, fmt.Errorf("%w: %w (run %s -h)", ErrUsage, err, fs.Name())
		}

		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}

		pos = append(pos, args[0])
		args = args[1:]
	}
}

func need(pos []string, usage string) error {
	if len(pos) == 0 {
		return fmt.Errorf("%w: %s", ErrUsage, usage)
	}

	return nil
}

// multi is a repeatable, comma-splitting string flag.
type multi []string

func (m *multi) String() string { return strings.Join(*m, ",") }

func (m *multi) Set(v string) error {
	for p := range strings.SplitSeq(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			*m = append(*m, p)
		}
	}

	return nil
}

func parsePriority(v string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(v), "P"))
	if err != nil || n < 0 || n > 4 {
		return 0, fmt.Errorf("%w: priority %q (want 0-4 or P0-P4)", ErrUsage, v)
	}

	return n, nil
}

func optMinutes(v string) (*int, error) {
	if v == "" {
		return nil, nil //nolint:nilnil // nil means "not given"
	}

	m, err := plan.ParseMinutes(v)
	if err != nil {
		return nil, err //nolint:wrapcheck // already wrapped
	}

	return &m, nil
}

func shortActor(s string) string {
	if strings.HasPrefix(s, "user:") || len(s) <= 12 {
		return s
	}

	return s[:8]
}
