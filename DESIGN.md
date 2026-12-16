# Design

## Goal

An agent should be able to keep a plan current as a side effect of working,
and a human should be able to read progress, what is waiting, and an ETA at
any time, across many sessions and worktrees on one machine. The agent writes;
the human mostly reads, and occasionally answers queued questions.

## Architecture

```text
cmd/tk            thin main: version, wiring, exit codes (2 = usage)
internal/cli      commands, text/JSON rendering, Claude Code hook handlers
internal/plan     pure derivations: ready/blocked, progress, calibration, forecast
internal/store    SQLite persistence; every mutation also appends an event
internal/project  which plan a directory belongs to (git origin, worktree, branch)
plugin/           Claude Code plugin: hooks.json + the taime-keeper skill
```

`plan` takes issues and dependencies as values and never touches the
database. All scheduling logic lives there and is tested without SQLite.

## Data model

Based on beads, ported to SQLite (beads itself now runs on Dolt).

| Table | Purpose |
| --- | --- |
| `projects` | key (normalized origin URL) and id prefix |
| `issues` | beads fields (title, description, acceptance criteria, notes, status, priority 0-4, type, assignee, timestamps, close reason) plus `wait_on`, `worktree`, `branch`, `est_active_min`, `est_wait_min`, `est_basis`, `active_sec`, `wait_sec`, `state_since` |
| `dependencies` | `(issue_id, depends_on_id, type)` with type `blocks`, `parent-child`, `related`, `discovered-from` |
| `labels`, `comments`, `links` | annotations; links are typed (`pr`, `ci`, `artifact`, `commit`, `doc`) |
| `events` | append-only audit log (see below) |
| `questions` | async question queue with delivery tracking |
| `sessions` | hook-observed agent sessions: worktree, branch, last seen, tool and work calls this turn |

Types are `milestone`, `goal`, `checkpoint`, `bug`, `chore` (`task`,
`feature`, and `epic` are accepted as aliases). Statuses are `open`,
`in_progress`, `waiting`, `deferred`, `closed`. Blocked is derived, as in
beads: an issue is blocked when it, or any ancestor, has an open `blocks`
dependency. Ready means open, not blocked, not a milestone, and no open
children.

IDs are `prefix-xxxx`, four random base36 characters, growing on collision.
The prefix comes from the repository name (`taime-keeper` gives `tk`) and can
be set with `tk init --prefix`.

## Time model

Each issue accumulates two clocks from its own status history: `active_sec`
while `in_progress`, `wait_sec` while `waiting`. A transition folds the open
interval into the right bucket, so actuals need no transcript parsing and
work for any agent or human.

Estimates mirror the clocks: `est_active_min` (agent and machine busy) and
`est_wait_min` (review, CI, human, resources), plus `est_basis`, the
reasoning. The skill asks the model to estimate relative to similar closed
issues (`tk similar`) and say whether this one is faster or slower and why.
There is deliberately no distribution modeling at estimate time.

## Forecast

`plan.Forecast` is intentionally simple and explainable:

1. **Calibration**: the median of actual / estimated over closed leaves,
   separately for active and wait, applied once there are 3 samples and
   clamped to [0.25, 4].
2. **Remaining** per open leaf: calibrated estimate minus time already spent,
   floored at 0 (flagged as overrun). Unestimated leaves count at the median
   estimate and are reported.
3. **Critical path**: the longest chain through `blocks` edges, ancestor
   blockers, and parent-to-children edges, where each leaf costs its remaining
   active + wait.
4. **Projection**: max(critical path, total remaining active / slots), where
   slots is the number of live sessions (seen in the last 30 minutes) or
   `--slots`. Claims idle for 30 minutes, or held by an ended session, are
   released first and take no slot. `tk status` says which bound binds.

Waits overlap with other work, so they lengthen the critical path but do not
consume slots. This is the main difference from tools that sum everything.

## History

`events` is append-only, in the spirit of sys-guardian's journal: current
state lives in `issues`, history in `events`, written in the same
transaction. Kinds include `created`, `updated` (with `field`), `claimed`,
`status`, `closed`, `reopened`, `estimated` (old and new estimate, basis, and
the elapsed time at the moment of re-estimating), `dep_added`, `linked`,
`commented`, `asked`, `answered`, `session_start`, `session_end`, and
`snapshot`.

`snapshot` events record the forecast (remaining, critical path, ETA, slots,
calibration) on every close and session start. That gives burndown and
forecast drift for free later, without a separate metrics store.

## Hooks

The binary is the hook handler (`tk hook <event>`), reading Claude Code's
JSON on stdin. Hooks never fail the session: errors go to stderr and the exit
code stays 0. Only `Stop` ever returns a decision, and it blocks at most once
per stop (`stop_hook_active`).

Attribution: the session id from hook input is the actor for hook writes.
Commands the agent runs use `TK_ACTOR`, which the SessionStart hook writes to
`CLAUDE_ENV_FILE`, falling back to `CLAUDE_CODE_SESSION_ID`, then
`user:$USER`. The Stop check is "events by this actor since the turn
started", so attribution matters.

## Concurrency

SQLite in WAL mode with a 10 s busy timeout and immediate transactions.
Many sessions write small transactions, so contention is negligible. The
pure-Go `modernc.org/sqlite` driver keeps `CGO_ENABLED=0` cross-builds
working.

## Testing

- `internal/plan`: table-style unit tests on hand-built graphs (ready,
  critical path, calibration, fill, progress, durations).
- `internal/store`: real SQLite in a temp directory with a fake clock (time
  accounting across transitions, cycles, parent replacement, questions,
  sessions).
- `internal/cli`: drives `cli.Run` in process against a fresh database, fake
  clock, and injected env, including every hook with recorded JSON inputs.
  `TestMain` isolates HOME, XDG, and git config.
