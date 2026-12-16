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
