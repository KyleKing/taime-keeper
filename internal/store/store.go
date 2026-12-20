// Package store persists taime-keeper's plan in one SQLite database shared by
// every checkout, worktree, and session on the machine.
//
// The data model follows beads (github.com/steveyegge/beads): issues with a
// type, status, and priority; typed dependencies (blocks, parent-child, ...);
// labels; comments; and an append-only events table that is the audit log.
// taime-keeper adds estimates split into active (agent/machine) and wait
// minutes, accumulated actuals per state, links to PRs and artifacts, an async
// question queue, and a sessions table for the hooks.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" driver
)

// dbDirPerm keeps the database directory private to the user.
const dbDirPerm = 0o700

// ErrNotFound is returned when an issue, question, or session does not exist.
var ErrNotFound = errors.New("not found")

// Store is a handle on the database. It is safe for concurrent use; SQLite in
// WAL mode with a busy timeout serializes writers across processes.
type Store struct {
	db  *sql.DB
	now func() time.Time
	ids io.Reader
}

// Option configures Open.
type Option func(*Store)

// WithClock replaces time.Now, for tests.
func WithClock(now func() time.Time) Option {
	return func(s *Store) { s.now = now }
}

// WithIDs draws issue id suffixes from r instead of crypto/rand, so a fixture
// produces the same ids on every run. Ids are drawn inside write transactions,
// so r need not be safe for concurrent use.
func WithIDs(r io.Reader) Option {
	return func(s *Store) { s.ids = r }
}

// DefaultPath answers where the database lives: $TK_DB, else
// $XDG_DATA_HOME/taime-keeper/tk.db, else ~/.local/share/taime-keeper/tk.db.
// The same path on every OS keeps hooks and docs simple.
func DefaultPath() (string, error) {
	if p := os.Getenv("TK_DB"); p != "" {
		return p, nil
	}

	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("locating home directory: %w", err)
		}

		base = filepath.Join(home, ".local", "share")
	}

	return filepath.Join(base, "taime-keeper", "tk.db"), nil
}

// Open opens (creating if needed) the database at path and migrates it.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), dbDirPerm); err != nil {
		return nil, fmt.Errorf("creating database directory: %w", err)
	}

	dsn := "file:" + path +
		"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}

	s := &Store{db: db, now: time.Now, ids: rand.Reader}
	for _, opt := range opts {
		opt(s)
	}

	if err := s.migrate(ctx); err != nil {
		_ = db.Close() //nolint:errcheck // the migration error is the one worth reporting

		return nil, err
	}

	return s, nil
}

// Close releases the database.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("closing database: %w", err)
	}

	return nil
}

// Now answers the store's clock, truncated to the second it persists.
func (s *Store) Now() time.Time { return s.now().UTC().Truncate(time.Second) }

const schemaVersion = 6

const schema = `
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);

CREATE TABLE IF NOT EXISTS projects (
  key        TEXT PRIMARY KEY,
  prefix     TEXT NOT NULL,
  created_at TEXT NOT NULL,
  workspace  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS issues (
  id                  TEXT PRIMARY KEY,
  project             TEXT NOT NULL REFERENCES projects(key),
  title               TEXT NOT NULL,
  description         TEXT NOT NULL DEFAULT '',
  acceptance_criteria TEXT NOT NULL DEFAULT '',
  notes               TEXT NOT NULL DEFAULT '',
  status              TEXT NOT NULL DEFAULT 'open',
  wait_on             TEXT NOT NULL DEFAULT '',
  priority            INTEGER NOT NULL DEFAULT 2,
  issue_type          TEXT NOT NULL DEFAULT 'goal',
  assignee            TEXT NOT NULL DEFAULT '',
  worktree            TEXT NOT NULL DEFAULT '',
  branch              TEXT NOT NULL DEFAULT '',
  est_active_min      INTEGER,
  est_wait_min        INTEGER,
  est_basis           TEXT NOT NULL DEFAULT '',
  active_sec          INTEGER NOT NULL DEFAULT 0,
  wait_sec            INTEGER NOT NULL DEFAULT 0,
  state_since         TEXT NOT NULL,
  created_at          TEXT NOT NULL,
  created_by          TEXT NOT NULL DEFAULT '',
  updated_at          TEXT NOT NULL,
  started_at          TEXT,
  closed_at           TEXT,
  close_reason        TEXT NOT NULL DEFAULT '',
  due                 TEXT NOT NULL DEFAULT '',
  until               TEXT NOT NULL DEFAULT '',
  handoff             TEXT NOT NULL DEFAULT '',
  repo                TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS issues_project_status ON issues(project, status);

CREATE TABLE IF NOT EXISTS dependencies (
  issue_id      TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
  depends_on_id TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
  type          TEXT NOT NULL DEFAULT 'blocks',
  created_at    TEXT NOT NULL,
  created_by    TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (issue_id, depends_on_id)
);
CREATE INDEX IF NOT EXISTS dependencies_target ON dependencies(depends_on_id);

CREATE TABLE IF NOT EXISTS labels (
  issue_id TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
  label    TEXT NOT NULL,
  PRIMARY KEY (issue_id, label)
);

CREATE TABLE IF NOT EXISTS comments (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  issue_id   TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
  author     TEXT NOT NULL,
  text       TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS links (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  issue_id   TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL,
  url        TEXT NOT NULL,
  title      TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  UNIQUE (issue_id, url)
);

-- Append-only audit log. Never updated or deleted by tk.
CREATE TABLE IF NOT EXISTS events (
  id        INTEGER PRIMARY KEY AUTOINCREMENT,
  ts        TEXT NOT NULL,
  project   TEXT NOT NULL,
  issue_id  TEXT NOT NULL DEFAULT '',
  actor     TEXT NOT NULL DEFAULT '',
  kind      TEXT NOT NULL,
  old_value TEXT NOT NULL DEFAULT '',
  new_value TEXT NOT NULL DEFAULT '',
  data      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS events_project_ts ON events(project, id);
CREATE INDEX IF NOT EXISTS events_issue ON events(issue_id);
CREATE INDEX IF NOT EXISTS events_actor ON events(actor, id);

CREATE TABLE IF NOT EXISTS questions (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  project      TEXT NOT NULL,
  issue_id     TEXT NOT NULL DEFAULT '',
  asked_by     TEXT NOT NULL DEFAULT '',
  question     TEXT NOT NULL,
  answer       TEXT NOT NULL DEFAULT '',
  answered_by  TEXT NOT NULL DEFAULT '',
  asked_at     TEXT NOT NULL,
  answered_at  TEXT,
  delivered_at TEXT
);

CREATE TABLE IF NOT EXISTS sessions (
  id              TEXT PRIMARY KEY,
  project         TEXT NOT NULL,
  worktree        TEXT NOT NULL DEFAULT '',
  branch          TEXT NOT NULL DEFAULT '',
  started_at      TEXT NOT NULL,
  last_seen       TEXT NOT NULL,
  last_prompt_at  TEXT,
  tool_calls      INTEGER NOT NULL DEFAULT 0,
  work_calls      INTEGER NOT NULL DEFAULT 0,
  ended_at        TEXT
);

CREATE TABLE IF NOT EXISTS session_worktrees (
  session_id TEXT NOT NULL,
  worktree   TEXT NOT NULL,
  last_seen  TEXT NOT NULL,
  PRIMARY KEY (session_id, worktree)
);

CREATE TABLE IF NOT EXISTS transcript_sessions (
  path       TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  size       INTEGER NOT NULL,
  mtime_ns   INTEGER NOT NULL,
  cwd        TEXT NOT NULL DEFAULT '',
  started_at TEXT NOT NULL,
  ended_at   TEXT NOT NULL,
  tool_calls INTEGER NOT NULL DEFAULT 0,
  failures   INTEGER NOT NULL DEFAULT 0,
  retries    INTEGER NOT NULL DEFAULT 0,
  record     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS transcript_sessions_id ON transcript_sessions(session_id);
CREATE INDEX IF NOT EXISTS transcript_sessions_ended ON transcript_sessions(ended_at);

CREATE TABLE IF NOT EXISTS transcript_refs (
  path TEXT NOT NULL REFERENCES transcript_sessions(path) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  ref  TEXT NOT NULL,
  rule TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (path, kind, ref)
);
CREATE INDEX IF NOT EXISTS transcript_refs_ref ON transcript_refs(kind, ref);

CREATE TABLE IF NOT EXISTS reservations (
  path       TEXT PRIMARY KEY,
  person     TEXT NOT NULL,
  reason     TEXT NOT NULL DEFAULT '',
  until      TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
`

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("migrating schema: %w", err)
	}

	if err := s.addColumn(ctx, "sessions", "work_calls", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}

	if err := s.addColumn(ctx, "projects", "workspace", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}

	for _, column := range []string{"due", "until", "handoff", "repo"} {
		if err := s.addColumn(ctx, "issues", column, "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}

	if err := s.addColumn(ctx, "questions", "withdrawn_at", "TEXT"); err != nil {
		return err
	}

	if err := s.backfillWaitOn(ctx); err != nil {
		return err
	}

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO meta(key, value) VALUES ('schema_version', ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, strconv.Itoa(schemaVersion))
	if err != nil {
		return fmt.Errorf("recording schema version: %w", err)
	}

	return nil
}

// backfillWaitOn fills an empty wait_on from the issue's latest status event
// that names one, so calibration can group older closed issues by wait kind.
func (s *Store) backfillWaitOn(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE issues SET wait_on = COALESCE((
		SELECT json_extract(e.data, '$.wait_on') FROM events e
		WHERE e.issue_id = issues.id AND json_valid(e.data) AND json_extract(e.data, '$.wait_on') IS NOT NULL
		ORDER BY e.id DESC LIMIT 1), '') WHERE wait_on = ''`)
	if err != nil {
		return fmt.Errorf("backfilling wait_on: %w", err)
	}

	return nil
}

// addColumn adds a column that databases created before it lack.
func (s *Store) addColumn(ctx context.Context, table, column, definition string) error {
	var n int

	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n)
	if err != nil {
		return fmt.Errorf("reading %s columns: %w", table, err)
	}

	if n > 0 {
		return nil
	}

	if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column+" "+definition); err != nil {
		return fmt.Errorf("adding %s.%s: %w", table, column, err)
	}

	return nil
}

// tx runs fn in one immediate transaction, committing when fn succeeds.
func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}

	if err := fn(tx); err != nil {
		_ = tx.Rollback() //nolint:errcheck // fn's error is the one worth reporting

		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing: %w", err)
	}

	return nil
}

const timeLayout = time.RFC3339

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

func formatTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}

	return formatTime(*t)
}

func parseTime(v string) time.Time {
	t, err := time.Parse(timeLayout, v)
	if err != nil {
		return time.Time{}
	}

	return t
}

func parseNullTime(v sql.NullString) *time.Time {
	if !v.Valid || v.String == "" {
		return nil
	}

	t := parseTime(v.String)

	return &t
}
