package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Workspaces answers the keys of every project registered as a workspace.
func (s *Store) Workspaces(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM projects WHERE workspace = 1 ORDER BY key`)
	if err != nil {
		return nil, fmt.Errorf("listing workspaces: %w", err)
	}

	return scanStrings(rows, "listing workspaces")
}

// ProjectKeys answers every project's key.
func (s *Store) ProjectKeys(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM projects ORDER BY key`)
	if err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}

	return scanStrings(rows, "listing projects")
}

// SetWorkspace marks the project key as a workspace.
func (s *Store) SetWorkspace(ctx context.Context, key string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE projects SET workspace = 1 WHERE key = ?`, key); err != nil {
		return fmt.Errorf("registering workspace %s: %w", key, err)
	}

	return nil
}

// ProjectLocations answers, for every project with any, the checkouts its issues were claimed in
// and its sessions ran in.
func (s *Store) ProjectLocations(ctx context.Context) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, worktree FROM issues WHERE worktree != ''
		UNION SELECT project, worktree FROM sessions WHERE worktree != '' ORDER BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("reading project locations: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	out := map[string][]string{}

	for rows.Next() {
		var project, worktree string
		if err := rows.Scan(&project, &worktree); err != nil {
			return nil, fmt.Errorf("reading project locations: %w", err)
		}

		out[project] = append(out[project], worktree)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading project locations: %w", err)
	}

	return out, nil
}

// Move puts issues, with their questions, and sessions into project to, keeping each issue's id.
// An issue with no repository takes repo. With whole set, the questions of from that name no
// issue move too. Each moved issue records a moved event; earlier events keep the project they
// were written under.
func (s *Store) Move(ctx context.Context, actor, to, repo string, issues, sessions []string, whole string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range issues {
			if err := s.moveIssue(ctx, tx, actor, to, repo, id); err != nil {
				return err
			}
		}

		for _, id := range sessions {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET project = ? WHERE id = ?`, to, id); err != nil {
				return fmt.Errorf("moving session %s: %w", id, err)
			}
		}

		if whole == "" {
			return nil
		}

		_, err := tx.ExecContext(ctx, `UPDATE questions SET project = ? WHERE project = ? AND issue_id = ''`, to, whole)
		if err != nil {
			return fmt.Errorf("moving the questions of %s: %w", whole, err)
		}

		return nil
	})
}

func (s *Store) moveIssue(ctx context.Context, tx *sql.Tx, actor, to, repo, id string) error {
	from, err := issueProject(ctx, tx, id)
	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `UPDATE issues SET project = ?,
		repo = CASE WHEN repo = '' THEN ? ELSE repo END WHERE id = ?`, to, repo, id); err != nil {
		return fmt.Errorf("moving %s: %w", id, err)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE questions SET project = ? WHERE issue_id = ?`, to, id); err != nil {
		return fmt.Errorf("moving the questions on %s: %w", id, err)
	}

	return s.event(ctx, tx, to, id, actor, "moved", from, to, nil)
}

func scanStrings(rows *sql.Rows, what string) ([]string, error) {
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []string

	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}

		out = append(out, v)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}

	return out, nil
}
