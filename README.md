# taime-keeper

`tk` keeps a plan for AI coding-agent work that the agent maintains and you
read. Milestones group goals, goals have checkpoints, and everything has a
status, an estimate split into **active** (agent and machine) and **wait**
(review, CI, human, resources) time, links to PRs and artifacts, and a full
history. One SQLite database on your machine is shared by every checkout,
worktree, and Claude Code session, so at any moment `tk status` answers:

- what is done, in progress, waiting (and on what), ready, and blocked
- how much agent work and waiting is left, the critical path, and an ETA
- which sessions are live or idle, and what each one holds
- which questions the agents queued for you

The data model follows [beads](https://github.com/steveyegge/beads). The
estimation approach borrows from
[realtime-est](https://github.com/TomAsh97e/realtime-est), but stays simpler:
the agent estimates relative to similar closed work, and tk calibrates.
[docs/PLANNING.md](docs/PLANNING.md) has the comparison, roadmap, and open
questions.

> Status: MVP. CLI, hooks, and skill only. A TUI is planned next.

## Install

```bash
go install github.com/kyleking/taime-keeper/cmd/tk@latest
```

Or download a binary from the
[releases](https://github.com/kyleking/taime-keeper/releases), or
`brew install --cask kyleking/tap/taime-keeper` once a release is cut.

### Claude Code plugin (hooks + skill)

```text
/plugin marketplace add kyleking/taime-keeper
/plugin install taime-keeper@taime-keeper
```

The plugin needs `tk` on `PATH`. Every hook is a no-op without it.

To wire the hooks by hand instead, add this to `~/.claude/settings.json` (or
a project's `.claude/settings.json`) and copy
[`plugin/skills/taime-keeper`](plugin/skills/taime-keeper) into
`~/.claude/skills/`:

```json
{
  "hooks": {
    "SessionStart": [{ "hooks": [{ "type": "command", "command": "tk hook session-start" }] }],
    "UserPromptSubmit": [{ "hooks": [{ "type": "command", "command": "tk hook user-prompt" }] }],
    "PostToolUse": [{ "matcher": "*", "hooks": [{ "type": "command", "command": "tk hook post-tool" }] }],
    "Stop": [{ "hooks": [{ "type": "command", "command": "tk hook stop" }] }],
    "SessionEnd": [{ "hooks": [{ "type": "command", "command": "tk hook session-end" }] }]
  }
}
```

## What the hooks do

| Hook | Effect |
| --- | --- |
| `SessionStart` | Registers the session (worktree, branch). Injects a briefing: the working rules plus current status, scoped to the project. Exports `TK_ACTOR` so the agent's `tk` commands are attributed to the session. Records a forecast snapshot. |
| `UserPromptSubmit` | Starts a turn and delivers answers to queued questions. |
| `PostToolUse` | Heartbeat and tool counter. After `gh pr create` (or an artifact publish), links the URL to the session's in-progress issue and suggests `tk wait --on review`. Delivers answers mid-turn. |
| `Stop` | If the turn made several tool calls (`TK_STOP_MIN_TOOLS`, default 5) and recorded nothing in tk, blocks once and asks the agent to update the plan. `TK_STOP_NUDGE=1` also nudges a session holding nothing toward ready work. `TK_STOP_HOOK=off` disables it. |
| `SessionEnd` | Marks the session ended. |

## Quick start

```bash
tk init                                   # optional: registers the repo; prefix from its name
M=$(tk create "Ship v1" -t milestone -q)
A=$(tk create "SQLite store" --parent $M --active 90m --basis "first principles" -q)
B=$(tk create "CLI" --parent $M --blocked-by $A --active 2h --wait 4h --basis "like A, larger; needs review" -q)
tk start $A
tk wait $A --on review                    # parked; agent moves on
tk ask $B "Should export match beads exactly?" --park
tk answer 1 "Close enough"                # you answer whenever; the agent gets it next turn
tk close $A --reason "merged #3"
tk status
```

Example `tk status` (from the quick start above, plus a third goal in progress):

```text
github.com/kyleking/taime-keeper  (2026-12-16 04:39)
2 open · 1 in progress · 1 waiting · 0 ready · 1 blocked · 0 deferred · 0 closed
Forecast: 4h15m agent work + 4h00m waiting left · critical path 7h30m · ETA Wed 12:09 (in 7h30m; critical path binds)
Uncalibrated: 0/3 closed estimates so far

Milestones
  tk-41aq  Ship v1  [..........] 0/3  left 4h15m +4h00m wait  done in ~7h30m

In progress
  tk-cir3  P2 goal       in_progress      Hooks + skill  [est 45m]
      by 3f2a9c1d in claude/hooks

Waiting
  tk-1rp0  P2 goal       waiting:review   SQLite store  [est 1h30m]  #store
      on review for 0m

Blocked
  tk-egdi  P1 goal       open             CLI CRUD  [est 2h00m +4h00m wait]  #cli
      by tk-1rp0

Open questions (answer with: tk answer <n> "...")
  #1 tk-egdi Should export match beads JSONL exactly?  (asked 0m ago)
```

## Commands

`tk --help` lists everything; `tk <command> -h` shows flags. Flags may come
before or after arguments, and most commands accept `--json`.

| Area | Commands |
| --- | --- |
| Create and edit | `create`, `update`, `estimate`, `dep add/rm`, `label add/rm`, `link`, `comment` |
| Status | `start`, `wait --on review\|ci\|human\|resource\|external`, `defer`, `open`, `close`, `reopen` |
| Views | `status`, `ready`, `blocked`, `list`, `show`, `similar`, `calibrate`, `sessions` |
| Questions | `ask [--park]`, `questions`, `answer` |
| History | `log`, `export [--events]` |
| Setup | `init [--prefix]`, `where`, `prime`, `hook <event>` |

## Where data lives

`$TK_DB`, else `$XDG_DATA_HOME/taime-keeper/tk.db`, else
`~/.local/share/taime-keeper/tk.db`. Projects are keyed by the normalized
`origin` URL, so SSH and HTTPS clones and every worktree share a plan.
`TK_PROJECT` overrides the key. `tk export` writes JSONL for backup or
handoff.

## Development

```bash
mise install && hk install --mise
mise run ci
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for the workflow and
[DESIGN.md](DESIGN.md) for the architecture.

## License

[MIT](LICENSE)
