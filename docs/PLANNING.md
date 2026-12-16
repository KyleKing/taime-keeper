# Planning: comparison, roadmap, open questions

Written 2026-12-16 alongside the MVP. Each section ends with what tk should
take from the tool.

## Why this exists

Running several Claude Code sessions across checkouts on limited CPU and RAM
leaves agents idle: waiting on review, waiting on CI, or waiting on a question
nobody saw. Progress lives in transcripts and scattered artifacts, so
handoff and recovery are slow. tk makes the plan an explicit, shared, cheap
thing the agent updates as it works, with time as a first-class field.

## Comparison

### beads (`bd`, steveyegge/beads → gastownhall/beads)

Git-backed issue graph as agent memory. Hash ids, typed dependencies, `bd
ready`, `bd prime` on SessionStart/PreCompact, JSONL export, and a large CLI
(claims with compare-and-swap, gates, defer, epics). Storage moved from
SQLite+JSONL to Dolt. No time model: one optional `estimated_minutes`, no
actuals, no forecast.

| | beads | tk |
| --- | --- | --- |
| Storage | Dolt (MySQL dialect), synced through git refs | One SQLite file per machine, shared by all repos and worktrees |
| Scope | Per repository, travels with git | Per machine, keyed by origin URL |
| Types | bug, feature, task, epic, chore, decision, gate, ... | milestone, goal, checkpoint, bug, chore (aliases for task/epic) |
| Blocked | Derived from `blocks` and the parent chain | Same |
| Waiting | `gate` issues (gh:run, gh:pr, timer, human) | `waiting` status with `wait_on`, timed as wait |
| Time | `estimated_minutes` only | Active and wait estimates with a basis, actuals per state, calibration, critical path, ETA |
| Sessions | `closed_by_session`, leases, heartbeat | Sessions table from hooks: live/idle, slots for the forecast |
| Human questions | `bd human` / `respond` | `tk ask`, answered in the TUI, delivered into the next turn by hooks |
| History | `events` table | `events` table plus forecast snapshots |

Take: the data model (done), `prime` (done), JSONL export (done). Later:
claim compare-and-swap (`--if-status`), gates that resolve themselves
(poll `gh` for PR merged or CI finished), `tk import` from `.beads/issues.jsonl`.

### realtime-est (TomAsh97e/realtime-est)

Claude Code plugin with a Stop hook. Estimates are in tool calls (a range),
converted to P10-P90 wall-clock time with a log-log fit on your own
transcripts plus a Monte Carlo over residuals. Three clocks: core agent time,
compute (any tool call over 60 s), and human review gaps between turns.
Append-only JSONL. No tasks, dependencies, milestones, or parallelism, and
matching estimates to actuals by cwd collides across worktrees.

| | realtime-est | tk |
| --- | --- | --- |
| Estimate unit | Tool calls (range) + compute minutes + checkpoints | Minutes: active and wait, plus a written basis |
| Actuals | Parsed from transcript JSONL | Status transitions (works without transcripts, for any agent or human) |
| Uncertainty | P10/P50/P80/P90 | A point estimate and a median-ratio calibration factor |
| Scope | One estimate, one window | A dependency graph with a critical path |
| Attribution | cwd prefix | Session id and worktree |

Take: separating agent time from compute and human time (done as active vs
wait). Later, and only if point estimates prove too coarse: derive
compute time from PostToolUse durations (tool calls over N seconds), and
optional P50/P90 from the spread of the calibration ratios.

### sys-guardian (KyleKing/sys-guardian)

Not a planner. It is the reference for the history design: an append-only
JSONL journal of snapshots, decisions (with candidates and a human-readable
reason), and actions, kept separate from current state, tailed with filters
by `status` and `export --events`, rotated by size, and run in observe-only mode first so
the journal doubles as tuning data.

Take: append-only events beside current state (done), filtered tailing
(`tk export --events --kind/--actor/--since`, done), periodic snapshots (done on close and
session start). Later: `decision` events when tk recommends what to work
next, with the candidates and the reason; retention or rotation; a dry-run
mode for automatic transitions.

### Others surveyed

- **Taskmaster AI**: PRD → tasks with complexity scores. No time.
- **Backlog.md**: markdown tasks with a Kanban board. No time.
- **CCPM**: PRD → GitHub issues → parallel agents in worktrees.
- **agent-progress**: closest UI (Gantt and Kanban HTML), no forecast.
- **gantt-dashboard**, **task-eta-mcp**, **Epoch**, **agent-elapsed**: forecasting experiments with little adoption.
- **Vibe Kanban, Claude Squad, Conductor, Agent Orchestrator, Gas Town**: run agents in parallel; none forecast.
- **Pushary, Omnara, claude-push**: ask-human tools that block until answered; tk's queue does not block.
- **Claude Code Tasks** (TaskCreate, `CLAUDE_CODE_TASK_LIST_ID`): native and shared, but storage is undocumented and there is no time model. Worth an importer later.

## What the MVP covers

- [x] Beads-style data model in SQLite, shared machine-wide, keyed by origin
- [x] CRUD CLI: create, update, status transitions, deps, labels, links, comments
- [x] Milestone, goal, and checkpoint grouping; statuses including waiting with reasons
- [x] Active and wait estimates with a basis; actuals from status time
- [x] `show --similar` and the calibration in `status --full` for relative estimation; a calibrated forecast with critical path and slots
- [x] Async question queue with parking and hook delivery
- [x] Append-only event log, forecast snapshots, JSONL export
- [x] Hooks: briefing, heartbeat, PR/artifact auto-link, answer delivery, Stop check, session end
- [x] Skill with the workflow and estimation guidance; plugin and marketplace manifest

## Roadmap

1. **TUI** (`tk` with no arguments), in milestones that are separate from
   semver releases:
   - **T1 Read and answer**: Inbox (questions, `waiting:human`, fired
     follow-ups, late goals) with inline answers, and Goals with an overview
     Gantt when nothing is selected and a goal's own Gantt (estimate,
     actual, forecast) when one is. Work, Sessions, and Log follow the same
     overview-or-detail pattern. Answering is the only write.
   - **T2 Steer**: close, defer, reopen, release a claim, set a due day or
     priority, promote or drop a follow-up, and comment. Each edit is an
     event by `user:*`, and the next turn's hook hands the agent a digest of
     what the human changed since its last turn, the way answers are
     delivered today, so the agent re-plans instead of overwriting.
   - **T3 Order**: record the order the human asked for and flag work
     started out of that order, or a goal slipping behind one queued after
     it, in the Inbox and the briefing.
   - **T4 Audit**: use the history (estimate vs actual, waits per kind,
     Stop-hook nudges, out-of-order starts) to propose edits to the skill and
     the briefing, so the agent's own guidance improves from its data.
2. **Self-resolving waits**: for `waiting:review` and `waiting:ci` with a PR
   link, poll `gh` (or use PR webhooks) and move to open when CI finishes or
   the PR is approved or merged. This learns real review and CI latency per
   repository, which makes wait estimates much better.
3. **Scheduler**: `tk next` picks for a session given its worktree, what
   other sessions hold, and free slots, and logs a `decision` event with the
   candidates and the reason. Pair with an opt-in Stop nudge (exists as
   `TK_STOP_NUDGE=1`).
4. **Resource-aware slots**: derive slots from load average and free memory
   (sys-guardian style) instead of counting live sessions; record waits on
   `resource` when the machine is saturated.
5. **Claims**: compare-and-swap on `start` so two sessions cannot take the
   same issue. `tk status` already releases claims whose holder ended or went idle
   for 30 minutes.
6. **Interop**: `tk import` for beads JSONL and Claude Code Tasks; optional
   GitHub Issues or Linear sync for milestones.
7. **Publishing**: `tk status --format md|html` for a Claude artifact or
   gist, so status is readable from a phone.
8. **Retention**: compact or prune old events and snapshots; size the database.

## Open questions

- **Scope of a plan.** Per origin URL works for one repository. Does
  cross-repository work (a change in a library and its consumer) need
  multi-project milestones, or is `tk status --all` enough?
- **Stop hook strictness.** Five tool calls with no tk write is a guess.
  Too strict and it nags; too lax and the plan goes stale. Tune from the
  event log after a few weeks. Should it count only edit and bash tools?
- **Who closes waits.** Should the agent always move waiting back to open, or
  should tk do it from PR and CI state (roadmap item 2)? Both, probably, with
  tk winning when it has evidence.
- **Estimate granularity.** Goals or checkpoints? Estimating checkpoints is
  more accurate but more overhead. The forecast counts leaves only, so either
  works. Watch what the model does by default.
- **Calibration scope.** Per project, per label, or per model? Per project
  for now; `show --similar --all` gives cross-project anchors. Model changes may
  shift the ratio; snapshot data can show it.
- **Human time.** Time spent waiting on the user is the biggest lever and the
  least visible. Should answer latency feed the wait estimates for
  `human` automatically?
- **Remote sessions.** Cloud sessions do not share the local database.
  Options: export and import on handoff, a small sync server, or Dolt-style
  sync like beads. Out of scope until the local loop is proven.
- **Transcript actuals.** Status-based actuals miss time the agent spent
  before claiming or after forgetting to close. Is a realtime-est-style
  transcript cross-check worth the dependency on an undocumented format?
