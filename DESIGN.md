# Design

## Goal

An agent should be able to keep a plan current as a side effect of working,
and a human should be able to read progress, what is waiting, and an ETA at
any time, across many sessions and worktrees on one machine. The agent writes;
the human mostly reads, and occasionally answers queued questions.

## Architecture

```text
cmd/tk            thin main: version, wiring, exit codes (2 = usage)
internal/cli      commands for agents and integrations, text/JSON rendering, Claude Code hook handlers
internal/checkout who holds or reserved each sibling checkout (holders derived from issues and sessions)
internal/report   the shared Report value behind tk status, the briefing, and the TUI
internal/tui      Bubble Tea reader; tui/gantt draws the timeline
internal/scenario seeded mock plans for tests and demos
internal/pulls    what each open PR needs next, from GitHub
internal/plan     pure derivations: ready/blocked, progress, calibration, forecast
internal/store    SQLite persistence; every mutation also appends an event
internal/transcripts the incremental index of Claude Code transcripts and the rules that match a session to its PRs
internal/project  which plan a directory belongs to (workspace, git origin, worktree, branch)
plugin/           Claude Code plugin: hooks.json + the taime-keeper skill
```

`plan` takes issues and dependencies as values and never touches the
database. All scheduling logic lives there and is tested without SQLite.

## TUI

`internal/tui` is a Bubble Tea v2 reader over the same plan the CLI writes. It
reads through a `Source` with three methods: `Load` returns a snapshot without
writing, `Reconcile` applies what changed outside tk (merged PRs, fired
triggers) and may query GitHub, and `Answer` records a reply to a question and
unparks its issue. `Answer` is the TUI's only write. The CLI implements
`Source` over `store`, and tests implement it over a seeded database.

A snapshot carries one `internal/report` `Report`, the value `tk status`, the
SessionStart briefing, and forecast snapshots already use, plus the events,
sessions, and issue details the tabs need. The TUI derives nothing the CLI
could not print, so the numbers on screen and in `tk status` cannot drift.

Every tab follows one pattern: an overview when nothing is selected, a detail
pane for the selected row, and `esc` back to the overview. The overview answers
"what needs me" at a glance, and the detail answers "why". `internal/tui/gantt`
draws the timeline for the Goals overview and the Goals and Work details. It
turns spans (estimate, actual, wait, forecast) into classed text runs and leaves
color to the caller, so width and window math are tested without a terminal.

The layout is tabs over a list with a reading pane, not one screen of four
panes. A multi-pane dashboard reads well above roughly 100 columns and poorly
below it, while tabs degrade to a list plus a detail. Time is the product, so
the Goals tab leads with the Gantt, and the Inbox is a triage queue meant to
reach zero.

`internal/scenario` seeds named plans (`empty`, `cold-start`, `busy`, `late`,
`inbox`, `long`) for the fake project `github.com/acme/rocket`, with ids and
timestamps fixed relative to a given `now`. Golden-frame tests, the manual
`tui:check` task, and the demo tape in `demo/tui.tape` all read the same
scenarios, so a screenshot in the README and a test frame come from one plan.

## Data model

Based on beads, ported to SQLite (beads itself now runs on Dolt).

| Table | Purpose |
| --- | --- |
| `projects` | key (normalized origin URL, or a folder path) and id prefix; a folder registered with `tk init` is a workspace |
| `issues` | beads fields (title, description, acceptance criteria, notes, status, priority 0-4, type, assignee, timestamps, close reason) plus `repo`, `wait_on`, `worktree`, `branch`, `est_active_min`, `est_wait_min`, `est_basis`, `active_sec`, `wait_sec`, `state_since`, `due`, `until`, `handoff` |
| `dependencies` | `(issue_id, depends_on_id, type)` with type `blocks`, `parent-child`, `related`, `discovered-from` |
| `labels`, `comments`, `links` | annotations; links are typed (`pr`, `ci`, `artifact`, `commit`, `doc`) |
| `events` | append-only audit log (see below) |
| `questions` | async question queue with delivery tracking |
| `sessions` | hook-observed agent sessions: worktree, branch, last seen, tool and work calls this turn |
| `transcript_sessions`, `transcript_refs` | one derived record per transcript file under `~/.claude/projects` (see Session records) and the PR URLs, branches, and commit SHAs it touched |
| `reservations` | a checkout path set aside for a person, with a reason and a last day |

Types are `milestone`, `goal`, `checkpoint`, `bug`, `chore`, `followup` (`task`,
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
issues (`tk show <id> --similar`) and say whether this one is faster or slower and why.
There is deliberately no distribution modeling at estimate time.

## Forecast

`plan.Forecast` is intentionally simple and explainable:

1. **Calibration**: the median of actual / estimated over closed leaves,
   applied once there are 3 samples and clamped to [0.25, 4]. Active time is
   calibrated per issue type and wait time per wait kind (`review`, `ci`,
   `human`, ...), each falling back to the pooled median until it has 3
   samples, because a CI wait and a human wait share nothing. A clock only
   counts when the issue ran it: an issue closed without being started or
   parked is bookkeeping, not a zero. `wait_on` outlives the wait, so a closed
   issue keeps the kind it last waited on.
2. **Remaining** per open leaf: calibrated estimate minus time already spent,
   floored at 0 (flagged as overrun). Unestimated leaves count at the median
   estimate and are reported. An issue parked on a kind with no wait estimate
   counts that kind's typical wait: the median actual wait of 3 or more
   closed issues, else a cold-start seed (review 21m, CI 7m, from measured
   push-to-merge and push-to-green medians).
3. **Critical path**: the longest chain through `blocks` edges, ancestor
   blockers, and parent-to-children edges, where each leaf costs its remaining
   active + wait.
4. **Projection**: max(critical path, total remaining active / slots), where
   slots is the most of live sessions (seen within the lease), in-progress
   issues, and `TK_SLOTS`, or `--slots` outright. Lapsed claims (see Leases) are
   released first and take no slot. `tk status` says which bound binds.

Waits overlap with other work, so they lengthen the critical path but do not
consume slots. This is the main difference from tools that sum everything.

## Goals and due dates

Any issue can carry a due day (`due`, a local `YYYY-MM-DD`). `plan.Goal`
gives a milestone's (or any issue's) progress and ETA: the later of its
critical-path finish and its own remaining active work over the slots. It is
**late** once its due day has ended, **no work tracked** when it is a
milestone with nothing under it, and **at risk** when its ETA falls after the
due day. `plan.Goals` orders open milestones as a tree (priority, then due
day, then age) and `plan.AtRisk` lists every flagged issue, worst first. Both
return structs, so `tk status`, the SessionStart briefing, and any other view
render the same model rather than re-deriving it.

`plan.Graph.Split` divides the week (from Monday, local time) into goals and
maintenance. An issue is goal work when it, or a milestone above it, carries
a label in `plan.GoalLabels`; everything else, from chores and CVE bumps to the
"outside the update" milestone, is maintenance. Spent time is the active time
each issue accrued since Monday, replayed from the `active_sec` its status
events record; planned time is the active estimate of leaves still open or
closed this week. `tk status` prints both shares against `TK_GOAL_SHARE`.

Bare `tk status` answers the common question (which goals land on time):
flagged issues, top-level milestones, what waits on the user, each open question
with its number (one on a closed issue is not listed, and returns if the issue
reopens), the live sessions and what each holds (so an agent does not claim the
same issue twice), and one line for the rest of the work. `--full`
adds nested milestones, the forecast with its calibration, and the in-progress,
waiting, ready, and blocked lists, which the briefing also uses. `--json` carries
the same report, including `open_questions`, `live_sessions`, `holds`, and
`forecast.calibration`.

The CLI is for agents and integrations: few commands, each with many flags.
People read and answer through the TUI, which calls the store and `internal/report`
directly, so no command exists only for a human.

## Merged PRs

`tk status` and SessionStart close every in-progress or waiting issue whose linked PRs have
all merged, from one `gh api graphql` query (10 s timeout) that also answers
deferred issues' GitHub triggers. A failed query
warns on stderr and changes nothing. Merges usually land from a queue long
after the agent parked the issue, so a hook on `gh pr merge` would miss most of
them.

## Open PRs before new work

`internal/pulls` reads the gh user's open PRs in the project's repositories (a project keyed
by a directory covers every checkout in it) and gives each one a next step and who takes it:
an agent, a person, or nobody yet. `tk next` prints the three lists, and `tk status`, `tk list
--ready`, and the briefing lead with a one-line summary. The snapshot is a file beside the
database, because every session shares one GitHub budget: `tk next` reads GitHub, and the
rest accept ten minutes of age.

PRs had waited far longer on an agent than on CI or review, so `tk start` refuses new work
while more ready PRs than `pulls.Limit` wait for one (drafts are listed and not counted).
The limit orders work and never idles a lane:

- A PR that an agent claimed, or that CI, review, the queue, or a person has, does not count
- A lane whose repository has no PR to take may start new work
- `--new "<why>"` starts work the user asked for, a step the user has to do, customer harm, a
  broken deploy, or work for a lane no PR fits, and the reason goes in the history

`tk start repo#N` claims a PR through the issue that links only that PR, making a chore when there is none. The
claim hides the PR until its next push or review, or for 90 minutes, so a finished agent needs
no cleanup step. A PR that only needs queueing is never hidden. A stack merges as one unit, so
only its top PR says to queue it.

A PR that has waited on an agent for more than two hours ranks ahead of the rest of `tk next`,
so a draft idle since yesterday no longer reads like one pushed ten minutes ago, and it says
"unowned for Nh" when no live session holds an issue linking it.

A PR waits on a person when its issue is parked with `tk wait --on human`, when its
description has an unticked checkbox that is not for after the merge, or when its review found
nothing and a peer still has to approve.

## Follow-ups, deferral, and handoff

A follow-up is an issue of type `followup`, linked `discovered-from` the issue
it came out of. It is an issue rather than its own table so it keeps ids, `tk
show`, history, and promotion for free: promoting is `tk update -t goal` and
dropping is `tk close`. It is never a leaf, so it carries no estimate and stays
out of the forecast and calibration until promoted. The cost is that `tk list --ready`
mixes follow-ups with work; the type column tells them apart.

`until` holds one trigger for a deferred issue: a moment, a GitHub issue or PR
closing (merged counts), or a tk issue closing. `tk create -t followup --until` and
`tk update --status deferred --until` both write it, and leaving `deferred` clears it.
`plan.Graph.Wakes` decides which triggers fired. The merged-PR check runs it in
the same pass and asks GitHub once for both, so a PR trigger fires on `tk
status` and session start; `tk list --ready` runs the pass without the query, so only
time and tk-issue triggers fire there.

`handoff` is the latest note a session left for whoever claims the issue next:
state, next step, and open questions, with links stored as ordinary issue links.
Writing one releases the writer's claim. Only the latest is kept on the issue;
earlier ones stay in `events`. The briefing shows handoffs on issues the
session holds (after a compact or resume) and on ready issues.

## Leases

A claim is a lease held by its session. Every hook the session fires and every
tk command it runs renews it; after `TK_LEASE` (default 30m) with neither, or
once the session ends, `tk status`, `tk next`, and SessionStart return its
in-progress issues to ready. Each gets a handoff written from its holder,
checkout, active time, and last comment, so `tk next` and the briefing offer it
to any session on the board. A claim in a reserved checkout never lapses,
because the person working there fires no hooks. A session's own claims never
lapse under it, so subagents that share a coordinator's session id hold their
work as long as the coordinator runs; closing on merge is what clears those.

## Workspaces

Lanes of several repositories sit side by side under one folder (`hq-0-cero`,
`irm-1-review`, ...), and one coordinator plans across them. Keying by origin
gave each repository its own board, so an item filed from an irm lane never
reached the coordinator's. A folder registered with `tk init` outside any
repository is a workspace, and any directory under it resolves to the folder's
board; `TK_PROJECT` still wins. Each issue records `repo`, the origin of the
checkout it was filed from, so a board that spans repositories still says
which one `repo#N` and a PR belong to.

`tk init` in the folder is also the migration: every project used inside it (a
folder under it, a repository cloned in it, or one whose claims or sessions ran
there) moves onto the board, ids unchanged, with a `moved` event per issue. A
project also used outside the folder moves only the issues claimed inside it,
and the command names the rest. Earlier events keep the project they were
written under, since `events` is never rewritten.

## Checkouts

Agents work in sibling checkouts of one repository (`hq-0-cero`, `hq-1-uno`, ...)
that share a plan only by project, so tk cannot see two agents land in one. A
checkout's holders are derived, not stored: an issue `in_progress` or `waiting`
with that `worktree`, and a live session whose `worktree` it is. A hold therefore
ends when the issue closes, the session ends, or `tk handoff` releases the claim,
and a holder quiet for the live window stays listed marked `STALE` (the
claim-release rule `tk status` already applies). Only a reservation is new state,
because a person's manual work leaves no issue or session behind.

`tk start` (and `create --start`) refuses a checkout another live holder has or a
person reserved, unless `--force`; a reservation is open to its own person, and a
lapsed one (past its last day) or a stale holder blocks nothing. SessionStart
puts a warning at the top of the briefing when its checkout is refused, and
`tk status` lists the held and reserved siblings under the same parent without
asking git. Branch and clean or dirty cost a `git status` per checkout, so only
`tk checkouts` pays for them.

## History

`events` is append-only, in the spirit of sys-guardian's journal: current
state lives in `issues`, history in `events`, written in the same
transaction. Kinds include `created`, `updated` (with `field`), `claimed`,
`status`, `closed`, `reopened`, `estimated` (old and new estimate, basis, and
the elapsed time at the moment of re-estimating), `dep_added`, `linked`,
`unlinked`, `commented`, `asked`, `answered`, `handoff`, `moved`, `session_start`,
`session_end`, and `snapshot`.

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

## Session records

`sessions` knows what the hooks saw. Sessions that never ran a hook, and everything a session did
between hooks, are in Claude Code's transcripts, which total tens of gigabytes. `tk sessions` and
`tk session show` first run `transcripts.Index`, which stats every `<projects>/*/*.jsonl` and
rereads only a file whose size or modification time differs from the indexed one, so an unchanged
tree costs a stat per file. A record outlives its transcript: rows are never pruned when Claude
Code deletes the file.

The reader is `aragonite/transcript.ReadRecord`, the only Claude Code transcript parser in the
family (wavez's benchmark reads the same package). A record holds the person's requests, the
question-tool answers, tool calls by name, failures, retries (a call repeating the tool and input
of a failed one), the time span, and the PRs, branches, and commit SHAs the shell touched. It holds
no assistant text and no tool output, so a secret a tool printed never reaches the database, and the
index makes no network or model call.

`tk session show` names each PR with every rule that matched it:

- `tk-link`: a PR link on an issue the session claimed or linked it to
- `pr-create`: the URL printed by a `gh pr create` the session ran
- `url`: the URL appeared in any other shell command or its output (a `gh pr list` names many)
- `branch`: an issue linking the PR has a branch the session created or pushed

A commit SHA seen in a push or commit is shown as evidence only, because tk holds no PR's commit
list to match it against.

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
