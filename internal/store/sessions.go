package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Session is one Claude Code (or other agent) session as the hooks see it.
// It lets tk tell which sessions are live, idle, or finished, and estimate
// how many parallel slots the plan can count on.
type Session struct {
	StartedAt    time.Time  `json:"started_at"`
	LastSeen     time.Time  `json:"last_seen"`
	LastPromptAt *time.Time `json:"last_prompt_at,omitempty"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
	ID           string     `json:"id"`
	Project      string     `json:"project"`
	Worktree     string     `json:"worktree,omitempty"`
	Branch       string     `json:"branch,omitempty"`
	ToolCalls    int        `json:"tool_calls"`
	WorkCalls    int        `json:"work_calls"`
}

// TouchSession upserts a session, refreshing last_seen. It answers whether
// the session is new.
func (s *Store) TouchSession(ctx context.Context, sess Session) (bool, error) {
	var created bool

	err := s.tx(ctx, func(tx *sql.Tx) error {
		now := formatTime(s.Now())

		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sessions(id, project, worktree, branch, started_at,
			last_seen) VALUES (?, ?, ?, ?, ?, ?)`, sess.ID, sess.Project, sess.Worktree, sess.Branch, now, now)
		if err != nil {
			return fmt.Errorf("recording session: %w", err)
		}

		n, _ := res.RowsAffected() //nolint:errcheck // sqlite always reports rows affected
		created = n > 0

		if err := touchWorktree(ctx, tx, sess.ID, sess.Worktree, now); err != nil {
			return err
		}

		if created {
			return nil
		}

		_, err = tx.ExecContext(ctx, `UPDATE sessions SET last_seen = ?, ended_at = NULL,
			worktree = CASE WHEN ? = '' THEN worktree ELSE ? END,
			branch = CASE WHEN ? = '' THEN branch ELSE ? END WHERE id = ?`,
			now, sess.Worktree, sess.Worktree, sess.Branch, sess.Branch, sess.ID)
		if err != nil {
			return fmt.Errorf("refreshing session: %w", err)
		}

		return nil
	})

	return created, err
}

func touchWorktree(ctx context.Context, tx *sql.Tx, id, worktree, now string) error {
	if worktree == "" {
		return nil
	}

	_, err := tx.ExecContext(ctx, `INSERT INTO session_worktrees(session_id, worktree, last_seen) VALUES (?, ?, ?)
		ON CONFLICT(session_id, worktree) DO UPDATE SET last_seen = excluded.last_seen`, id, worktree, now)
	if err != nil {
		return fmt.Errorf("recording session checkout: %w", err)
	}

	return nil
}

// WorktreeLastSeen answers when session last ran a hook from worktree, and false when it never did.
// Subagents share their parent's session id, so this is what tells their checkout's claims apart.
func (s *Store) WorktreeLastSeen(ctx context.Context, session, worktree string) (time.Time, bool, error) {
	var seen string

	err := s.db.QueryRowContext(ctx, `SELECT last_seen FROM session_worktrees WHERE session_id = ? AND worktree = ?`,
		session, worktree).Scan(&seen)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}

	if err != nil {
		return time.Time{}, false, fmt.Errorf("reading session checkout: %w", err)
	}

	return parseTime(seen), true, nil
}

// SessionPrompt marks the start of a user turn: it resets the turn's tool
// counter, which the Stop hook uses to decide whether the turn did work.
func (s *Store) SessionPrompt(ctx context.Context, id string) error {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET last_prompt_at = ?, last_seen = ?, tool_calls = 0,
			work_calls = 0 WHERE id = ?`, formatTime(s.Now()), formatTime(s.Now()), id)
		if err != nil {
			return err //nolint:wrapcheck // wrapped below
		}

		return seenInWorktree(ctx, tx, id, formatTime(s.Now()))
	})
	if err != nil {
		return fmt.Errorf("recording prompt: %w", err)
	}

	return nil
}

func seenInWorktree(ctx context.Context, tx *sql.Tx, id, now string) error {
	_, err := tx.ExecContext(ctx, `UPDATE session_worktrees SET last_seen = ? WHERE session_id = ?
		AND worktree = (SELECT worktree FROM sessions WHERE id = ?)`, now, id, id)

	return err //nolint:wrapcheck // callers wrap
}

// SessionToolCall counts one tool call in the current turn, and a work call
// when it edited files or touched commits or PRs.
func (s *Store) SessionToolCall(ctx context.Context, id string, work bool) error {
	worked := 0
	if work {
		worked = 1
	}

	err := s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sessions SET tool_calls = tool_calls + 1,
			work_calls = work_calls + ?, last_seen = ? WHERE id = ?`, worked, formatTime(s.Now()), id)
		if err != nil {
			return err //nolint:wrapcheck // wrapped below
		}

		return seenInWorktree(ctx, tx, id, formatTime(s.Now()))
	})
	if err != nil {
		return fmt.Errorf("counting tool call: %w", err)
	}

	return nil
}

// EndSession marks a session finished.
func (s *Store) EndSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET ended_at = ?, last_seen = ? WHERE id = ?`,
		formatTime(s.Now()), formatTime(s.Now()), id)
	if err != nil {
		return fmt.Errorf("ending session: %w", err)
	}

	return nil
}

const sessionColumns = `id, project, worktree, branch, started_at, last_seen, last_prompt_at, tool_calls,
	work_calls, ended_at`

func scanSession(row scanner) (Session, error) {
	var (
		sess          Session
		started, seen string
		prompt, ended sql.NullString
	)

	if err := row.Scan(&sess.ID, &sess.Project, &sess.Worktree, &sess.Branch, &started, &seen, &prompt,
		&sess.ToolCalls, &sess.WorkCalls, &ended); err != nil {
		return Session{}, err //nolint:wrapcheck // callers wrap with the query's context
	}

	sess.StartedAt, sess.LastSeen = parseTime(started), parseTime(seen)
	sess.LastPromptAt, sess.EndedAt = parseNullTime(prompt), parseNullTime(ended)

	return sess, nil
}

// GetSession answers one session.
func (s *Store) GetSession(ctx context.Context, id string) (Session, error) {
	sess, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, fmt.Errorf("session %q: %w", id, ErrNotFound)
	}

	if err != nil {
		return Session{}, fmt.Errorf("reading session: %w", err)
	}

	return sess, nil
}

// Sessions answers sessions in project (all when empty) seen since t, most
// recent first.
func (s *Store) Sessions(ctx context.Context, project string, since time.Time) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions
		WHERE (? = '' OR project = ?) AND last_seen >= ? ORDER BY last_seen DESC`,
		project, project, formatTime(since))
	if err != nil {
		return nil, fmt.Errorf("listing sessions: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []Session

	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("listing sessions: %w", err)
		}

		out = append(out, sess)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing sessions: %w", err)
	}

	return out, nil
}

// LastEventAt answers when actor last wrote to the event log, or the zero time.
func (s *Store) LastEventAt(ctx context.Context, actor string) (time.Time, error) {
	var ts sql.NullString

	if err := s.db.QueryRowContext(ctx, `SELECT max(ts) FROM events WHERE actor = ?`, actor).Scan(&ts); err != nil {
		return time.Time{}, fmt.Errorf("reading last event: %w", err)
	}

	return parseTime(ts.String), nil
}
