---
name: taime-keeper
description: Plan, estimate, and track multi-step coding work in tk (taime-keeper) so the user can see progress, what is waiting, and an ETA across sessions and worktrees. Use when starting or resuming multi-step work, when the SessionStart briefing shows a tk plan, when work will wait on review/CI/a human, when estimating how long something will take, or when the user asks for status, ETA, or what is left.
---

# taime-keeper (tk)

tk is a shared plan in one SQLite database on this machine. Every session and
worktree of a repository sees the same plan. You keep it current; the user
mostly reads it with `tk status`. The hooks brief you at session start, link
PRs you create, deliver answers to your queued questions, and ask you to
update the plan if a turn did real work without touching it.

## Shape of a plan

- **milestone**: a group of goals (`-t milestone`). Never worked directly.
- **goal**: a deliverable (the default type).
- **checkpoint**: a verifiable step inside a goal (`-t checkpoint --parent <goal>`).
- **bug** and **chore** behave like goals.
- **followup**: something to do later (`tk followup`). No estimate, outside the
  forecast, until you promote it with `tk update <id> -t goal`.
- Ordering: `--blocked-by <id>` (or `tk dep add <issue> <blocker>`). A parent
  finishes after its children; blockers on a milestone block everything under it.
- Statuses: `open` → `in_progress` (`tk start`) → `waiting` (`tk wait --on ...`)
  → `closed` (`tk close`). `deferred` sets work aside. "Blocked" is derived.

Make a plan for work with more than ~3 steps or more than ~30 minutes. Skip
it for one-off questions and tiny edits.

## Loop

```bash
tk ready                         # what can start now, by priority
tk start <id>                    # claim it (records session, worktree, branch)
# ... work ...
tk link <id> <url>               # PRs (auto-linked after `gh pr create`), CI runs, artifacts
tk wait <id> --on review         # parked: review | ci | human | resource | external
tk ready                         # take the next item instead of idling
tk close <id> --reason "merged in #12; added tests"
```

Discovered work: `tk create "..." --parent <goal> [--blocked-by <id>]`, then
estimate it. Progress notes: `tk comment <id> "..."` or
`tk update <id> --append-notes "..."`.

## Estimating

Every goal, checkpoint, bug, and chore gets an estimate. Estimate **relative
to similar past work**, not from scratch, and split the time by where it goes:

- **active**: time the agent and its machine are busy on the issue: reading,
  editing, running builds and tests, fixing failures.
- **wait**: time the issue sits blocked on something else: code review, CI
  queue, a human answer, a free CPU/RAM slot, an external system.

Steps:

1. `tk similar <id>` lists closed issues like this one with their estimate,
   what they actually took (active and wait), and the ratio. It also prints
   the calibration (how far off estimates have been, per issue type and per
   wait kind, and how long each kind of wait usually takes).
2. Pick the closest one or two. Decide if this one is **faster or slower**
   and say why in one line: more files, unfamiliar code, needs a migration,
   flaky tests, reuses a pattern that already exists, etc.
3. Decide the wait separately: will it need review? How long does review
   usually take here? Long CI? A question only the user can answer? Leave
   `--wait` off when you have no better guess than usual: an issue parked with
   `tk wait --on <kind>` and no wait estimate counts that kind's typical wait.
4. Record it:

   ```bash
   tk estimate <id> --active 45m --wait 4h --basis "like tk-a1b2 (40m) but two packages, slower; review ~4h as usual"
   ```

With no similar work yet, estimate from first principles and say so in
`--basis`. Do not model distributions or percentiles: one number each for
active and wait, plus the reasoning, is the point. tk calibrates the forecast
from estimate-vs-actual once a few issues close.

Re-estimate (`tk estimate <id> ...`) when you learn the scope changed
materially; the history keeps the old value.

## Not idling

- Before you wait on anything (review, CI, a long build, the user), move the
  issue to `waiting` and pick up `tk ready` work, ideally in another worktree.
- Questions that do not block everything: `tk ask <id> "question"` (add
  `--park` when that issue cannot continue without the answer). Keep working;
  the answer is injected into a later turn automatically.
- `tk sessions` shows other live sessions and what they hold, so you do not
  claim the same issue twice. `tk status` shows goals first; `tk status --full`
  shows the whole picture.
- Leave merged PRs to tk: `tk status` and session start close waiting issues
  whose linked PRs all merged.

## Due dates

A milestone or goal with a deadline gets one: `tk update <id> --due fri` (or
`YYYY-MM-DD`; a weekday means the next one, today included). `tk status` and the
session briefing open with every late, at-risk (ETA past the due day), or
untracked (no work under it) issue. When one shows, tell the user and re-plan
(add work, raise priority, or agree a new date) instead of letting it slip.

## Coordinated work across repositories

The plan belongs to a project key (the git origin by default), so a subagent
working in another repository's checkout sees a different, empty plan. When a
coordinator dispatches work into other repositories, read the key with
`tk where` and have each subagent export `TK_PROJECT=<that key>` before any
`tk` command. Subagents share the coordinator's session, so `tk status` counts
them as parallel slots by the distinct checkouts holding in-progress work.

## Later, not now

A follow-up is something you noticed that should happen after a condition, not
as part of the current work: "revisit the 24h window with more data", "delete
the old constant once December leaves the reporting period", "mark the issue
done only after the reboot". Do not file it as an ordinary goal, and do not
leave it in a PR body or a notes file.

```bash
tk followup <id> "Revisit the 24h window with more data" --until 2027-01-06
tk followup <id> "Mark o/r#812 done after the reboot" --until o/r#815   # PR merges or issue closes
tk followup "Delete PRE_MUTE_WINDOWS" --until <issue-id>                # a tk issue closes
tk followup                                                              # list them
```

`--until` takes a day (`YYYY-MM-DD`, `fri`), a delay (`3d`), a GitHub PR or
issue, or a tk issue id. When it fires the follow-up returns to `tk ready` and
`tk status`. Then promote it (`tk update <id> -t goal`, then estimate) or drop
it (`tk close <id> --reason "dropped: ..."`). Set existing work aside the same
way with `tk defer <id> --until ... --note "why"`.

## Ending a turn or session

Before you stop after real work: close what is done, park what waits, file
what you discovered, and note anything partial. If you are stopping or about to
compact with an issue unfinished, leave a handoff so the next session does not
re-derive your context:

```bash
tk handoff <id> --state "parser done, tz test red" --next "fix the tz test" \
  --question "keep UTC or local?" --link https://github.com/o/r/pull/9
```

It replaces any earlier handoff, releases your claim, and is shown by `tk start`,
`tk show`, and the session briefing. Keep it to what the next agent cannot
rediscover in a minute: no transcript, no diff narration. The Stop hook reminds you if
a turn with several edits or commits recorded nothing (set `TK_STOP_HOOK=off` to
disable it for a session).

## Reference

| Command | Use |
| --- | --- |
| `tk create "title" [-t type] [--parent id] [--blocked-by id] [-p 0-4] [-l label] [--active 30m] [--wait 2h] [--basis "..."] [--due fri] [-q]` | New issue |
| `tk show <id>` / `tk list [--status s] [-t type] [-l label] [--parent id]` | Inspect |
| `tk update <id> [--title] [-d] [--notes] [--append-notes] [-p] [-t] [--parent] [--due fri\|YYYY-MM-DD\|none]` | Edit |
| `tk start` / `tk wait --on X` / `tk defer [--until X]` / `tk open` / `tk close --reason` / `tk reopen` | Status |
| `tk followup [<id>] "..." [--until X]`, `tk handoff <id> --state "..." --next "..."` | Later; next session |
| `tk estimate <id> --active 45m --wait 2h --basis "..."` | Estimate |
| `tk dep add|rm <issue> <depends-on> [--type blocks|related|discovered-from]` | Ordering |
| `tk label add|rm <id> <label>...`, `tk link <id> <url>`, `tk comment <id> "..."` | Annotate |
| `tk ready`, `tk blocked`, `tk status [--full] [--slots N]`, `tk similar <id>`, `tk calibrate` | Views |
| `tk ask [<id>] "q" [--park]`, `tk questions`, `tk answer <n> "a"` | Async questions |
| `tk log [<id>] [--since 2h] [--kind closed]`, `tk sessions`, `tk export [--events]` | History |

IDs accept the bare suffix within a project (`a1b2` for `tk-a1b2`). Most
commands take `--json`.
