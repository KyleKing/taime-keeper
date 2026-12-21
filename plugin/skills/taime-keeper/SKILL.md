---
name: taime-keeper
description: Plan, estimate, and track multi-step coding work in tk (taime-keeper) so the user can see progress, what is waiting, and an ETA across sessions and worktrees. Use when starting or resuming multi-step work, when the SessionStart briefing shows a tk plan, when work will wait on review/CI/a human, when estimating how long something will take, or when the user asks for status, ETA, or what is left.
---

# taime-keeper (tk)

tk is a shared plan in one SQLite database on this machine. Every session and
worktree of a repository sees the same plan. You keep it current; the user
mostly reads it in the TUI. The hooks brief you at session start, link PRs you
create, deliver answers to your queued questions, and ask you to update the
plan if a turn did real work without touching it.

## Shape of a plan

- **milestone**: a group of goals (`-t milestone`). Never worked directly.
- **goal**: a deliverable (the default type).
- **checkpoint**: a verifiable step inside a goal (`-t checkpoint --parent <goal>`).
- **bug** and **chore** behave like goals.
- **followup**: something to do later (`tk create "..." -t followup`). No
  estimate, outside the forecast, until you promote it with `tk update <id> -t goal`.
- Ordering: `--blocked-by <id>` on `tk create` or `tk update`. A parent
  finishes after its children; blockers on a milestone block everything under it.
- Statuses: `open` → `in_progress` (`tk start`) → `waiting` (`tk wait --on ...`)
  → `closed` (`tk close`). `deferred` sets work aside. "Blocked" is derived.

Make a plan for work with more than ~3 steps or more than ~30 minutes. Skip
it for one-off questions and tiny edits.

## Loop

```bash
tk next                          # open PRs to move, questions to ask, then new work
tk start <repo#N>                # take a PR; it returns to tk next after its next push or review
tk start <id>                    # claim it (records session, worktree, branch)
# ... work ...
tk update <id> --link <url>      # PRs (auto-linked after `gh pr create`), CI runs, artifacts
tk wait <id> --on review         # parked: review | ci | human | resource | external
tk next                          # take the next item instead of idling
tk close <id> --reason "merged in #12; added tests"
```

Discovered work: `tk create "..." --parent <goal> [--blocked-by <id>]
[--active 20m --basis "..." --start]`: one call makes, estimates, and claims it. Progress notes: `tk update <id> --comment "..."` or
`--append-notes "..."`. `tk update` takes any mix of flags in one call.

Open PRs come first: while more than 20 ready ones wait for an agent, `tk start` refuses new work in a
lane that could take one. Take the PR it names. `--new "<which>"` is for work the user
asked for, a step the user has to do, customer harm, a broken deploy, or a lane no PR fits. File any other new idea with `tk create` and leave it.

## Estimating

Every goal, checkpoint, bug, and chore gets an estimate. Estimate **relative
to similar past work**, not from scratch, and split the time by where it goes:

- **active**: time the agent and its machine are busy on the issue: reading,
  editing, running builds and tests, fixing failures.
- **wait**: time the issue sits blocked on something else: code review, CI
  queue, a human answer, a free CPU/RAM slot, an external system.

Steps:

1. `tk show <id> --similar` lists closed issues like this one with their estimate,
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
   tk update <id> --active 45m --wait 4h --basis "like tk-a1b2 (40m) but two packages, slower; review ~4h as usual"
   ```

With no similar work yet, estimate from first principles and say so in
`--basis`. Do not model distributions or percentiles: one number each for
active and wait, plus the reasoning, is the point. tk calibrates the forecast
from estimate-vs-actual once a few issues close.

Re-estimate (`tk update <id> --active ...`) when you learn the scope changed
materially; the history keeps the old value.

## Not idling

- Before you wait on anything (review, CI, a long build, the user), move the
  issue to `waiting` and pick up the next item from `tk next`, ideally in another worktree.
- Questions that do not block everything: `tk ask <id> "question"` (add
  `--park` when that issue cannot continue without the answer). Keep working;
  the answer is injected into a later turn automatically.
- `tk status` shows goals first, then open questions and the live sessions with
  what each holds, so you do not claim the same issue twice. `tk status --full`
  adds the forecast, calibration, and every list.
- Leave merged PRs to tk: `tk status` and session start close in-progress and
  waiting issues whose linked PRs all merged.

## Due dates

A milestone or goal with a deadline gets one: `tk update <id> --due fri` (or
`YYYY-MM-DD`; a weekday means the next one, today included). `tk status` and the
session briefing open with every late, at-risk (ETA past the due day), or
untracked (no work under it) issue. When one shows, tell the user and re-plan
(add work, raise priority, or agree a new date) instead of letting it slip.

## Coordinated work across repositories

The plan belongs to a project key: the workspace folder when one holds the
checkout, else the git origin. Run `tk init` once in the folder that holds every
lane (outside any repository) so each checkout under it, of any repository, shares
one board; items keep their repository, shown by `tk show`. Without a workspace, a
subagent in another repository's checkout sees a different, empty plan, so have it
export `TK_PROJECT=<key from tk where>` before any `tk` command. Subagents share the coordinator's session, so `tk status` counts
them as parallel slots by the issues in progress. Set `TK_SLOTS=<n>` for the
agents you run in parallel when most wait on CI.

## Later, not now

A follow-up is something you noticed that should happen after a condition, not
as part of the current work: "revisit the 24h window with more data", "delete
the old constant once December leaves the reporting period", "mark the issue
done only after the reboot". Do not file it as an ordinary goal, and do not
leave it in a PR body or a notes file.

```bash
tk create "Revisit the 24h window with more data" -t followup --from <id> --until 2027-01-06
tk create "Mark o/r#812 done after the reboot" -t followup --from <id> --until o/r#815   # PR merges or issue closes
tk create "Delete PRE_MUTE_WINDOWS" -t followup --until <issue-id>                       # a tk issue closes
tk list -t followup                                                                       # list them
```

`--from` takes an issue id or a URL. `--until` takes a day (`YYYY-MM-DD`,
`fri`), a delay (`3d`), a GitHub PR or issue (`irm#22140` works when one of the
project's repositories is named irm), or a tk issue id. When it fires
the follow-up returns to `tk list --ready` and `tk status`. Then promote it
(`tk update <id> -t goal --active ...`) or drop it
(`tk close <id> --reason "dropped: ..."`). Set existing work aside the same way
with `tk update <id> --status deferred --until ... --note "why"`; return it with
`--status open`, which also reopens a closed issue.

tk lives only on Kyle's machine, and coworkers never see it. When you defer or
take work that a shared ticket or PR also tracks, set that external state in the
same turn: give it an assignee, a status that matches (for example Backlog when
deferred), and a one-line comment with who decides and by when. An open,
unassigned ticket backed only by a tk note invites a coworker to pick it up
(DEV-13227, Dec 21).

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
`tk show`, `tk next`, and the session briefing. A claim whose session fires no hook
for `TK_LEASE` (30m) lapses on its own, with a handoff built from your last
`tk update <id> --comment`, so comment as you go. Keep it to what the next agent cannot
rediscover in a minute: no transcript, no diff narration. The Stop hook reminds you if
a turn with several edits or commits recorded nothing (set `TK_STOP_HOOK=off` to
disable it for a session).

## Reference

| Command | Use |
| --- | --- |
| `tk create "title" [-t type] [--parent id] [--blocked-by id] [-p 0-4] [-l label] [--active 30m] [--wait 2h] [--basis "..."] [--due fri] [--start] [-q]` | New issue (`--start` claims it) |
| `tk create "..." -t followup [--from id\|url] [--until X]` | Later |
| `tk update <id> [--title] [-d] [--notes] [--append-notes] [-p] [-t] [--parent] [--due fri\|YYYY-MM-DD\|none]` | Edit fields |
| `tk update <id> --active 45m --wait 2h --basis "..."` | Estimate (re-estimating keeps history) |
| `tk update <id> [--label x] [--unlabel y] [--blocked-by id] [--related id] [--discovered-from id] [--rm-dep id]` | Labels and ordering |
| `tk update <id> [--link url]... [--unlink url]... [--link-kind k] [--link-title t] [--comment "..."]` | Links and comments |
| `tk update <id> --status deferred\|open [--until X] [--note "..."]` | Set aside, return, reopen |
| `tk next [-n N]` | What to do next |
| `tk start <id\|repo#N> [--new "why"]` / `tk wait --on X` / `tk close --reason` | Status |
| `tk checkouts [--reserve <dir>... --why "..."]` | Which sibling checkouts are held or reserved; `tk start` refuses a held or reserved one unless `--force` |
| `tk handoff <id> --state "..." --next "..."` | Next session |
| `tk list [--ready [-n N] \| --blocked] [--status s] [-t type] [-l label] [--parent id]` | Find work |
| `tk show <id> [--similar [-n 8] [--all] \| --history [--since 2h] [--kind closed]]` | Inspect, compare, history |
| `tk status [--full] [--slots N]` | Goals, ETA, questions, sessions, calibration |
| `tk ask [<id>] "q" [--park]` | Async question (the user answers in the TUI) |
| `tk export [--events [--since 24h] [--kind k] [--actor x]]` | JSONL |

IDs accept the bare suffix within a project (`a1b2` for `tk-a1b2`). Most
commands take `--json`.
