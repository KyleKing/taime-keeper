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
