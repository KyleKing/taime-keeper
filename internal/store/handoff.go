package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// SetHandoff replaces the issue's handoff, attaches links, and releases the
// actor's claim, so the issue is ready for the next session that starts it.
func (s *Store) SetHandoff(ctx context.Context, actor, id string, h Handoff, links []Link) (Issue, error) {
	if strings.TrimSpace(h.State+h.Next) == "" {
		return Issue{}, fmt.Errorf("%w: a handoff needs a state or a next step", ErrInvalid)
	}

	h.By, h.At = actor, s.Now()

	raw, err := json.Marshal(h)
	if err != nil {
		return Issue{}, fmt.Errorf("encoding handoff: %w", err)
	}

	err = s.tx(ctx, func(tx *sql.Tx) error {
		cur, err := scanIssue(tx.QueryRowContext(ctx, `SELECT `+issueColumns+` FROM issues WHERE id = ?`, id))
		if err != nil {
			return fmt.Errorf("reading issue %q: %w", id, err)
		}

		if _, err := tx.ExecContext(ctx, `UPDATE issues SET handoff = ?, updated_at = ? WHERE id = ?`,
			string(raw), formatTime(h.At), id); err != nil {
			return fmt.Errorf("writing handoff: %w", err)
		}

		if err := s.event(ctx, tx, cur.Project, id, actor, "handoff", "", h.Next,
			map[string]any{"state": h.State, "questions": h.Questions}); err != nil {
			return err
		}

		for _, l := range links {
			if _, err := s.insertLink(ctx, tx, actor, cur.Project, id, l); err != nil {
				return err
			}
		}

		if cur.Status != StatusInProgress {
			return nil
		}

		return s.applyTransition(ctx, tx, actor, cur, Transition{Status: StatusOpen, Reason: "handed off"})
	})
	if err != nil {
		return Issue{}, err
	}

	return s.GetIssue(ctx, id)
}
