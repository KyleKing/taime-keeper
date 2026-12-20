# taime-keeper

`tk` keeps a plan for AI coding-agent work that the agent maintains and you
read. Milestones group goals, goals have checkpoints, and everything has a
status, an estimate split into **active** (agent and machine) and **wait**
(review, CI, human, resources) time, links to PRs and artifacts, and a full
history. One SQLite database on your machine is shared by every checkout,
worktree, and Claude Code session, so at any moment `tk status` answers:

- which goals will miss their due date, and which already have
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

> Status: MVP. CLI, hooks, and skill, plus a TUI (bare `tk` in a terminal)
> where you answer queued questions and see which goals land on time.

## The TUI

Bare `tk` in a terminal opens a reader for the plan. Five tabs (`1` to `5`, or
`tab`) show an overview until you select a row, then that row's detail. `esc`
returns to the overview.

![tk TUI tour: answer a question, read the Gantt, zoom, then Work, Sessions, and Log](docs/images/tui.gif)

| Tab | Overview | Detail |
| --- | --- | --- |
| Inbox | what waits on you, by kind, and the oldest | the question, what it parks, and an inline answer box |
| Goals | a Gantt of every goal, with its legend beneath | predicted against actual time per issue, and the critical path |
| Work | counts by status and the estimate calibration | one issue with its history and similar closed work |
| Sessions | an activity strip back to the earliest session of the last day | what a session holds and its recent events |
| Log | events per hour by kind | one event |

Keys: `j`/`k` select, `r` or `enter` answers a question, `+`/`_` zoom the
Gantt, `h`/`l` scroll it, `0` refits it, `/` filters the log, `:` opens the
command palette, `ctrl+l` reloads and checks GitHub, `?` lists every key, and
`q` quits.

`tk sessions` lists Claude Code sessions from their transcripts, and `tk session show <id-prefix>`
gives one session's requests, question answers, tool calls, failures, retries, and the PRs it
touched with the rule that matched each (both take `--json`). Only new or grown transcripts are
read, and the index keeps derived facts rather than transcript text.

Answering a question in the Inbox is the only write the TUI makes. The agent
receives the answer on its next turn. Agents and scripts use the commands
below, not the TUI, and `tk answer` no longer exists.

## Install

```bash
brew install --cask kyleking/tap/taime-keeper
```

Or download a binary from the
[releases](https://github.com/kyleking/taime-keeper/releases).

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
| `SessionStart` | Registers the session (worktree, branch). Injects a briefing: the working rules plus the `tk status` summary, scoped to the project. Exports `TK_ACTOR` so the agent's `tk` commands are attributed to the session. Records a forecast snapshot. |
| `UserPromptSubmit` | Starts a turn and delivers answers to queued questions. |
| `PostToolUse` | Heartbeat, tool counter, and a work counter for edits, commits, and PR changes. After `gh pr create` (or an artifact publish), links the URL to the session's in-progress issue and suggests `tk wait --on review`. Delivers answers mid-turn. |
| `Stop` | Heartbeat. If the turn made several edits, commits, or PR changes (`TK_STOP_MIN_TOOLS`, default 5) and recorded nothing in tk, blocks once and asks the agent to update the plan. `TK_STOP_NUDGE=1` also nudges a session holding nothing toward ready work. `TK_STOP_HOOK=off` disables it. |
| `SessionEnd` | Marks the session ended. |

## Quick start

```bash
tk init                                   # optional: registers the repo; prefix from its name
M=$(tk create "Ship v1" -t milestone --due fri -q)
A=$(tk create "SQLite store" --parent $M --active 90m --basis "first principles" -q)
B=$(tk create "CLI" --parent $M --blocked-by $A --active 2h --wait 4h --basis "like A, larger; needs review" -q)
tk start $A
tk wait $A --on review                    # parked; agent moves on
tk ask $B "Should export match beads exactly?" --park   # listed in tk status; the answer reaches the agent next turn
tk close $A --reason "merged #3"
tk status
```

Example `tk status` from the quick start with `--due wed`, plus a third goal in
progress, before the answer and close (goals first; `tk status --full` adds nested milestones, the forecast, and the in-progress,
waiting, ready, and blocked lists):

```text
github.com/kyleking/taime-keeper  (2026-12-16 11:19)

Goals
  tk-mqd0  Ship v1                                           [..........]  0/3   due Wed Dec 16  ETA Wed 19:10

Waiting on you: 0
Questions: 1 open
  #1 tk-dxlu Should export match beads exactly?  (asked 12m ago)
Work: 1 in progress · 1 waiting · 0 ready · 1 blocked · all done ETA Wed 19:10
More: tk status --full
```

Late, at-risk, and untracked goals lead the output on lines starting with `!`.

## Commands

`tk --help` lists everything; `tk <command> -h` shows flags. Flags may come
before or after arguments, and most commands accept `--json`.

| Area | Commands |
| --- | --- |
| Create | `create` (`-t followup --from <id\|url> [--until fri\|o/r#5\|r#5\|<id>]` files something for later) |
| Edit | `update <id>`: fields, `--due fri\|YYYY-MM-DD`, `--active/--wait/--basis`, `--label/--unlabel`, `--blocked-by/--related/--discovered-from/--rm-dep`, `--link`, `--unlink`, `--comment`, `--status deferred\|open [--until]` |
| Next | `next` (open PRs an agent can move with the one action each needs, those waiting over 2h first and marked when unowned, questions to ask a person, handed-off and lapsed claims, then new work), `start repo#N` (take a PR) |
| Status | `start` (new work is refused while more than 20 ready PRs wait for an agent, unless `--new "<why>"`), `wait --on review\|ci\|human\|resource\|external`, `close` |
| Next session | `handoff <id> --state --next [--question] [--link]` |
| Views | `status [--full]` (goals, ETA, questions, live sessions, calibration), `list [--ready\|--blocked] [-t followup]`, `show <id> [--similar\|--history]` |
| Checkouts | `checkouts [--root DIR]` (who holds or reserved each sibling checkout), `checkouts --reserve <dir>... [--for P] [--why T] [--until fri]`, `checkouts --unreserve <dir>...`; `start --force` overrides a refusal |
| Questions | `ask [--park]` (people answer in the TUI) |
| Export | `export [--events --since --kind --actor]` |
| Setup | `init [--prefix] [--dry-run]` (in a folder outside any repo: makes it a workspace), `where`, `prime`, `hook <event>` |

## Where data lives

`$TK_DB`, else `$XDG_DATA_HOME/taime-keeper/tk.db`, else
`~/.local/share/taime-keeper/tk.db`. Projects are keyed by the normalized
`origin` URL, so SSH and HTTPS clones and every worktree share a plan. A folder
registered with `tk init` outside any repository is a workspace: every checkout
under it, of any repository, shares the folder's board, and each item keeps the
repository it came from. `tk init` moves items already filed under those repositories
onto the board, keeping their ids; `--dry-run` lists them first.
`TK_PROJECT` overrides the key. A session's claims lapse back to ready, with a
handoff from the last comment, once it fires no hook and runs no tk command for
`TK_LEASE` (default 30m), unless the checkout is reserved. `tk status` splits
the week's spent and planned time into goals (work under a milestone labeled
`goal` or `reliability-update`) and maintenance (the rest), against
`TK_GOAL_SHARE` (default 70) percent for goals. `TK_SLOTS=<n>` sets the least parallel agents the
forecast counts on. `TK_OFFLINE=1` skips every GitHub query
(next, start, status, session start, and the TUI). The last read of your open PRs is kept
in `prs-*.json` beside the database. `tk export` writes JSONL for backup.

## Development

```bash
mise install && hk install --mise
mise run ci
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for the workflow and
[DESIGN.md](DESIGN.md) for the architecture.

## License

[MIT](LICENSE)
