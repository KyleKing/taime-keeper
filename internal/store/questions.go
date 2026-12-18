package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Question is an entry in the async question queue: an agent asks, keeps
// working on something else, and the answer is delivered into its next turn
// by a hook.
type Question struct {
	AskedAt     time.Time  `json:"asked_at"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
	WithdrawnAt *time.Time `json:"withdrawn_at,omitempty"`
	Project     string     `json:"project"`
	IssueID     string     `json:"issue_id,omitempty"`
	AskedBy     string     `json:"asked_by,omitempty"`
	Question    string     `json:"question"`
	Answer      string     `json:"answer,omitempty"`
	AnsweredBy  string     `json:"answered_by,omitempty"`
	ID          int64      `json:"id"`
}

func questionRef(id int64) map[string]any { return map[string]any{"question_id": id} }

// Ask queues a question. When park is set and the question is about an
// issue, the issue moves to waiting on human until it is answered.
func (s *Store) Ask(ctx context.Context, actor, project, issueID, text string, park bool) (Question, error) {
	var id int64

	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO questions(project, issue_id, asked_by, question, asked_at)
			VALUES (?, ?, ?, ?, ?)`, project, issueID, actor, text, formatTime(s.Now()))
		if err != nil {
			return fmt.Errorf("queueing question: %w", err)
		}

		if id, err = res.LastInsertId(); err != nil {
			return fmt.Errorf("queueing question: %w", err)
		}

		if err := s.event(ctx, tx, project, issueID, actor, "asked", "", text,
			questionRef(id)); err != nil {
			return err
		}

		if !park || issueID == "" {
			return nil
		}

		cur, err := scanIssue(tx.QueryRowContext(ctx, `SELECT `+issueColumns+` FROM issues WHERE id = ?`, issueID))
		if err != nil {
			return fmt.Errorf("reading issue %q: %w", issueID, err)
		}

		return s.applyTransition(ctx, tx, actor, cur, Transition{Status: StatusWaiting, WaitOn: WaitHuman})
	})
	if err != nil {
		return Question{}, err
	}

	return s.GetQuestion(ctx, id)
}

// Answer records the answer. If the question parked its issue and no other
// question on that issue is still open, the issue returns to open so it shows
// up as ready again.
func (s *Store) Answer(ctx context.Context, actor string, id int64, text string) (Question, error) {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var project, issueID string

		err := tx.QueryRowContext(ctx, `SELECT project, issue_id FROM questions WHERE id = ?`, id).
			Scan(&project, &issueID)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("question %d: %w", id, ErrNotFound)
		}

		if err != nil {
			return fmt.Errorf("reading question: %w", err)
		}

		if _, err := tx.ExecContext(ctx, `UPDATE questions SET answer = ?, answered_by = ?, answered_at = ?,
			delivered_at = NULL WHERE id = ?`, text, actor, formatTime(s.Now()), id); err != nil {
			return fmt.Errorf("answering: %w", err)
		}

		if err := s.event(ctx, tx, project, issueID, actor, "answered", "", text,
			questionRef(id)); err != nil {
			return err
		}

		return s.unparkIfAnswered(ctx, tx, actor, issueID)
	})
	if err != nil {
		return Question{}, err
	}

	return s.GetQuestion(ctx, id)
}

// Withdraw closes a question without an answer, for one that is moot or was asked by mistake. It unparks the
// issue like Answer does and records a "withdrawn" event carrying reason.
func (s *Store) Withdraw(ctx context.Context, actor string, id int64, reason string) (Question, error) {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var project, issueID string

		err := tx.QueryRowContext(ctx, `SELECT project, issue_id FROM questions WHERE id = ?`, id).
			Scan(&project, &issueID)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("question %d: %w", id, ErrNotFound)
		}

		if err != nil {
			return fmt.Errorf("reading question: %w", err)
		}

		if _, err := tx.ExecContext(ctx, `UPDATE questions SET withdrawn_at = ? WHERE id = ?`,
			formatTime(s.Now()), id); err != nil {
			return fmt.Errorf("withdrawing: %w", err)
		}

		if err := s.event(ctx, tx, project, issueID, actor, "withdrawn", "", reason,
			questionRef(id)); err != nil {
			return err
		}

		return s.unparkIfAnswered(ctx, tx, actor, issueID)
	})
	if err != nil {
		return Question{}, err
	}

	return s.GetQuestion(ctx, id)
}

func (s *Store) unparkIfAnswered(ctx context.Context, tx *sql.Tx, actor, issueID string) error {
	if issueID == "" {
		return nil
	}

	var open int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM questions
		WHERE issue_id = ? AND answered_at IS NULL AND withdrawn_at IS NULL`, issueID).Scan(&open); err != nil {
		return fmt.Errorf("counting open questions: %w", err)
	}

	cur, err := scanIssue(tx.QueryRowContext(ctx, `SELECT `+issueColumns+` FROM issues WHERE id = ?`, issueID))
	if err != nil {
		return fmt.Errorf("reading issue %q: %w", issueID, err)
	}

	if open > 0 || cur.Status != StatusWaiting || cur.WaitOn != WaitHuman {
		return nil
	}

	return s.applyTransition(ctx, tx, actor, cur, Transition{Status: StatusOpen, Reason: "question answered"})
}

const questionColumns = `id, project, issue_id, asked_by, question, answer, answered_by, asked_at, answered_at,
	delivered_at, withdrawn_at`

func scanQuestion(row scanner) (Question, error) {
	var (
		q                              Question
		asked                          string
		answered, delivered, withdrawn sql.NullString
	)

	if err := row.Scan(&q.ID, &q.Project, &q.IssueID, &q.AskedBy, &q.Question, &q.Answer, &q.AnsweredBy, &asked,
		&answered, &delivered, &withdrawn); err != nil {
		return Question{}, err //nolint:wrapcheck // callers wrap with the query's context
	}

	q.AskedAt, q.AnsweredAt, q.DeliveredAt = parseTime(asked), parseNullTime(answered), parseNullTime(delivered)
	q.WithdrawnAt = parseNullTime(withdrawn)

	return q, nil
}

// GetQuestion answers one question.
func (s *Store) GetQuestion(ctx context.Context, id int64) (Question, error) {
	q, err := scanQuestion(s.db.QueryRowContext(ctx, `SELECT `+questionColumns+` FROM questions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Question{}, fmt.Errorf("question %d: %w", id, ErrNotFound)
	}

	if err != nil {
		return Question{}, fmt.Errorf("reading question: %w", err)
	}

	return q, nil
}

// QuestionFilter narrows Questions.
type QuestionFilter struct {
	Project     string
	Open        bool // unanswered, on an issue that is not closed
	Undelivered bool // answered but not yet delivered to an agent
}

// Questions answers matching questions, oldest first.
func (s *Store) Questions(ctx context.Context, f QuestionFilter) ([]Question, error) {
	where := []string{"(? = '' OR project = ?)"}
	args := []any{f.Project, f.Project}

	if f.Open {
		where = append(where, "answered_at IS NULL", "withdrawn_at IS NULL",
			"(issue_id = '' OR issue_id NOT IN (SELECT id FROM issues WHERE status = 'closed'))")
	}

	if f.Undelivered {
		where = append(where, "answered_at IS NOT NULL AND delivered_at IS NULL")
	}

	//nolint:gosec // G202: clauses are fixed strings; values are bound with ? placeholders
	q := `SELECT ` + questionColumns + ` FROM questions WHERE ` +
		strings.Join(where, " AND ") + ` ORDER BY id`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("listing questions: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []Question

	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, fmt.Errorf("listing questions: %w", err)
		}

		out = append(out, q)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing questions: %w", err)
	}

	return out, nil
}

// MarkDelivered records that the answers were injected into an agent's turn.
func (s *Store) MarkDelivered(ctx context.Context, ids []int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `UPDATE questions SET delivered_at = ? WHERE id = ?`,
				formatTime(s.Now()), id); err != nil {
				return fmt.Errorf("marking delivered: %w", err)
			}
		}

		return nil
	})
}
