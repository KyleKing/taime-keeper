## v0.9.0 (2026-12-20)

### Feat

- **cli**: add tk sessions and tk session show over the transcript index
- **store**: index Claude Code transcripts into session records

## v0.8.0 (2026-12-20)

### Feat

- merge subagent leases and workspace boards
- **show**: resolve repo#N to the issue that links the PR
- **next**: rank PRs waiting over two hours first and accept repo#N in --until
- **status**: split the week's time into goals and maintenance against a target
- **status**: lapse quiet sessions' claims back to ready with a handoff
- **init**: share one board across every checkout in a workspace folder
- **next**: put open PRs that need an agent ahead of new work

### Fix

- **status**: show the time zone in the header
- **merged**: close on merge for PR URLs named in comments
- **lease**: lapse a subagent's claim by its checkout's activity

## v0.7.0 (2026-12-18)

### Feat

- **cli**: answer or remove a question by number and list open questions in tk show
- **defer**: Accept an exact time for --until

### Fix

- **checkouts**: a finished session holds no checkout
- **links**: reject malformed GitHub PR links and add tk update --unlink
- **status**: drop open questions on closed issues from the list
- **checkouts**: judge a claim by its own checkout, not the first reserved one

## v0.6.0 (2026-12-17)

### Feat

- **tui**: trial a goals table and a one-line timeline side by side, switched with L
- **checkouts**: show who holds or reserved each sibling checkout and refuse claims on taken ones
- **tui**: color log outcomes, fold planning bursts, tag each row's session, and summarize today beside the log
- **tui**: fit the goals chart to the working day, say how far late a goal lands, and list what holds each one
- **tui**: draw each goal's and session's bar inside its list row on one shared axis
- **tui**: draw chart spans as background fills with direct ETA labels instead of a legend
- **tui**: merge each issue's events per minute in the log, fold session noise, and chart activity over the whole span

### Fix

- **tui**: draw only the Inbox count as a chip and the footer status in subtitle
- **tui**: keep glyph bars in stacked charts so neighboring rows stay apart
- **tui**: open on the first tab with rows and point empty tabs at the next one
- **tui**: put a blank line between rows of wrapping lists and above section headings
- **tui**: group the inbox, lead log rows with time, raise meta contrast, and keep stacked bars apart

## v0.5.1 (2026-12-17)

### Fix

- **tui**: widen the list on wide terminals, quiet waiting marks, add a chart legend, and split late from at risk

## v0.5.0 (2026-12-17)

### Feat

- **cli**: create --start, until implies deferral

### Fix

- **cli**: fill removed-command hints, count in-progress issues as slots, bound the briefing

## v0.4.1 (2026-12-17)

### Fix

- **tui**: zoom the chart around now so far due dates cannot scroll work away
- accept --related and --discovered-from on create
- **tui**: reset scroll margins on resize and drive the TUI end to end in a pty

## v0.4.0 (2026-12-17)

### Feat

- **tui**: add Work, Sessions, and Log tabs with overview and detail panes
- **tui**: focus the goal chart on open work with zoom and scroll
- **tui**: open an Inbox and Goals TUI from bare tk with inline answers
- **tui**: add a Gantt renderer for estimate, actual, and forecast
- consolidate the CLI into 15 agent-facing commands
- add named mock-data scenarios and tkseed for local TUI testing

### Refactor

- move the status report into its own package

## v0.3.0 (2026-12-16)

### Feat

- add follow-ups, defer --until triggers, and session handoffs

## v0.2.0 (2026-12-16)

### Feat

- **status**: lead with goals and due-date risk, calibrate per wait kind, close merged PRs

## v0.1.3 (2026-12-16)

### Fix

- **status**: release claims idle for 30 minutes or held by an ended session

## v0.1.2 (2026-12-16)

### Fix

- **hooks**: keep the session project, name answerers, count only edits, flag stale claims

## v0.1.1 (2026-12-16)

### Fix

- **ci**: pin golangci-lint-action to the mise golangci-lint version
- **release**: name release assets taime-keeper-<os>-<arch>

## v0.1.0 (2026-12-16)

### Feat

- **hooks**: plan-first briefing and no-plan Stop check
- tk MVP - beads-style plan in SQLite with estimates, hooks, and skill

### Fix

- **lint**: spell unparsable as typos expects
- **hooks**: pin hk 2.17.0 so hk check opens sha256 repositories
- **hooks**: link PRs only to the issue claimed in the calling worktree
- **cli**: accept --priority, count claim holders as slots, quiet flag errors
- **lint**: annotate cross-build subprocess for gosec G204
