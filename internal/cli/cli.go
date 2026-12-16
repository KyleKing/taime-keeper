// Package cli implements the tk command line: CRUD over the plan, views for
// humans and agents, and the Claude Code hook handlers.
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
}

// app is one invocation's state.
type app struct {
	env   Env
	st    *store.Store
	proj  project.Context
	actor string
}

type command struct {
	run     func(ctx context.Context, a *app, args []string) error
	summary string
}

func commands() map[string]command {
	return map[string]command{
		"create":    {cmdCreate, "Create a milestone, goal, checkpoint, bug, or chore"},
		"show":      {cmdShow, "Show one issue with deps, links, comments, and history"},
		"list":      {cmdList, "List issues (filter by status, type, label, parent)"},
		"update":    {cmdUpdate, "Change title, description, notes, priority, type, or parent"},
		"start":     {cmdStart, "Claim an issue for this session and mark it in progress"},
		"wait":      {cmdWait, "Park an issue on review, ci, human, resource, or external"},
		"defer":     {cmdDefer, "Set an issue aside, optionally --until a day, PR, or issue"},
		"open":      {cmdOpen, "Return a waiting, deferred, or in-progress issue to open"},
		"close":     {cmdClose, "Close an issue with a reason"},
		"reopen":    {cmdReopen, "Reopen a closed issue"},
		"estimate":  {cmdEstimate, "Set active (agent/machine) and wait minutes with a basis"},
		"dep":       {cmdDep, "Add or remove a dependency: dep add|rm <issue> <depends-on>"},
		"label":     {cmdLabel, "Add or remove labels: label add|rm <issue> <label>..."},
		"link":      {cmdLink, "Attach a PR, CI run, artifact, commit, or doc URL"},
		"comment":   {cmdComment, "Add a comment"},
		"ready":     {cmdReady, "List open, unblocked, workable issues"},
		"blocked":   {cmdBlocked, "List issues with open blockers"},
		"status":    {cmdStatus, "Progress, forecast/ETA, milestones, waiting, ready, questions"},
		"similar":   {cmdSimilar, "Closed issues like this one, with estimate vs actual"},
		"calibrate": {cmdCalibrate, "How past estimates compared with actuals"},
		"log":       {cmdLog, "The append-only event history"},
		"ask":       {cmdAsk, "Queue a question for the user without blocking"},
		"answer":    {cmdAnswer, "Answer a queued question"},
		"questions": {cmdQuestions, "List queued questions"},
		"sessions":  {cmdSessions, "List recent agent sessions, their work, and idleness"},
		"export":    {cmdExport, "Write issues (or events) as JSONL for backup"},
		"followup":  {cmdFollowup, "Note something to do later, optionally --until a day, PR, or issue"},
		"handoff":   {cmdHandoff, "Leave state, next step, and open questions for the next session"},
		"prime":     {cmdPrime, "Print the agent briefing the SessionStart hook injects"},
		"hook":      {cmdHook, "Claude Code hook handler: hook <event> (reads JSON on stdin)"},
		"where":     {cmdWhere, "Show the database path, project key, prefix, and actor"},
		"init":      {cmdInit, "Register this project, optionally with --prefix"},
	}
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
  TK_DB        database path (default $XDG_DATA_HOME/taime-keeper/tk.db)
  TK_PROJECT   override the project key (default: normalized git origin)
  TK_ACTOR     who is acting (default: $CLAUDE_CODE_SESSION_ID, else user:$USER)
`)

	return b.String()
}

// Run executes one tk command.
func Run(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, err := io.WriteString(env.Stdout, Usage())

		return err //nolint:wrapcheck // writing help has no context to add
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

	a := &app{env: env, st: st, proj: project.Detect(ctx, env.Dir), actor: actorFrom(env.Getenv)}

	p, err := st.EnsureProject(ctx, a.proj.Key, a.proj.Prefix, false)
	if err != nil {
		_ = st.Close() //nolint:errcheck // the project error is the one worth reporting

		return nil, err //nolint:wrapcheck // already wrapped
	}

	a.proj.Prefix = p.Prefix

	return a, nil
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

func need(pos []string, n int, usage string) error {
	if len(pos) < n {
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
