package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Event is one row of the append-only audit log. Every mutation tk makes
// writes one, in the same transaction, so the log is a complete history that
// can rebuild timings, replay forecasts, or hand work to another session.
type Event struct {
	TS       time.Time      `json:"ts"`
	Data     map[string]any `json:"data,omitempty"`
	Project  string         `json:"project"`
	IssueID  string         `json:"issue_id,omitempty"`
	Actor    string         `json:"actor,omitempty"`
	Kind     string         `json:"kind"`
	OldValue string         `json:"old_value,omitempty"`
	NewValue string         `json:"new_value,omitempty"`
	ID       int64          `json:"id"`
}

func (s *Store) event(ctx context.Context, tx *sql.Tx, project, issueID, actor, kind, oldV, newV string,
	data map[string]any,
) error {
	raw := ""

	if len(data) > 0 {
		b, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("encoding event data: %w", err)
		}

		raw = string(b)
	}

	_, err := tx.ExecContext(ctx, `INSERT INTO events(ts, project, issue_id, actor, kind, old_value, new_value, data)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, formatTime(s.Now()), project, issueID, actor, kind, oldV, newV, raw)
	if err != nil {
		return fmt.Errorf("recording %s event: %w", kind, err)
	}

	return nil
}

// RecordEvent appends an event that is not tied to another mutation, such as
// a forecast snapshot or a session starting.
func (s *Store) RecordEvent(ctx context.Context, e Event) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		return s.event(ctx, tx, e.Project, e.IssueID, e.Actor, e.Kind, e.OldValue, e.NewValue, e.Data)
	})
}

// EventFilter narrows Events. Zero values match everything.
type EventFilter struct {
	Since   time.Time
	Project string
	IssueID string
	Actor   string
	Kinds   []string
	Limit   int // newest N; 0 means 100
}

// Events answers matching events oldest first (the newest Limit of them).
func (s *Store) Events(ctx context.Context, f EventFilter) ([]Event, error) {
	var (
		where []string
		args  []any
	)

	add := func(clause string, v any) { where, args = append(where, clause), append(args, v) }

	if f.Project != "" {
		add("project = ?", f.Project)
	}

	if f.IssueID != "" {
		add("issue_id = ?", f.IssueID)
	}

	if f.Actor != "" {
		add("actor = ?", f.Actor)
	}

	if !f.Since.IsZero() {
		add("ts >= ?", formatTime(f.Since))
	}

	if len(f.Kinds) > 0 {
		where = append(where, "kind IN ("+strings.TrimSuffix(strings.Repeat("?,", len(f.Kinds)), ",")+")")
		for _, k := range f.Kinds {
			args = append(args, k)
		}
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}

	q := `SELECT id, ts, project, issue_id, actor, kind, old_value, new_value, data FROM events`
	if len(where) > 0 {
		//nolint:gosec // G202: clauses are fixed strings; values are bound with ? placeholders
		q += " WHERE " + strings.Join(where, " AND ")
	}

	q = `SELECT * FROM (` + q + ` ORDER BY id DESC LIMIT ?) ORDER BY id`

	rows, err := s.db.QueryContext(ctx, q, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("listing events: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []Event

	for rows.Next() {
		var (
			e       Event
			ts, raw string
		)

		if err := rows.Scan(&e.ID, &ts, &e.Project, &e.IssueID, &e.Actor, &e.Kind, &e.OldValue, &e.NewValue,
			&raw); err != nil {
			return nil, fmt.Errorf("listing events: %w", err)
		}

		e.TS = parseTime(ts)
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &e.Data) //nolint:errcheck // tk wrote it; a bad row just loses its data
		}

		out = append(out, e)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing events: %w", err)
	}

	return out, nil
}

// CountEventsSince answers how many events actor recorded since t.
func (s *Store) CountEventsSince(ctx context.Context, actor string, t time.Time) (int, error) {
	var n int

	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM events WHERE actor = ? AND ts >= ?
		AND kind NOT IN ('session_start', 'session_end', 'snapshot')`, actor, formatTime(t)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("counting events: %w", err)
	}

	return n, nil
}

// ActiveAt answers the active seconds each of project's issues had accrued at t, from the status
// event before t that last changed it. An issue with no such event had accrued none.
func (s *Store) ActiveAt(ctx context.Context, project string, t time.Time) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.issue_id, e.ts, e.new_value,
			COALESCE(json_extract(e.data, '$.active_sec'), 0)
		FROM events e JOIN issues i ON i.id = e.issue_id
		WHERE i.project = ? AND e.kind IN ('claimed', 'status', 'closed', 'reopened') AND e.ts < ?
			AND json_valid(e.data)
			AND e.id = (SELECT max(x.id) FROM events x WHERE x.issue_id = e.issue_id
				AND x.kind IN ('claimed', 'status', 'closed', 'reopened') AND x.ts < ?)`,
		project, formatTime(t), formatTime(t))
	if err != nil {
		return nil, fmt.Errorf("reading active time at %s: %w", formatTime(t), err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	out := map[string]int64{}

	for rows.Next() {
		var (
			id, ts, status string
			active         int64
		)

		if err := rows.Scan(&id, &ts, &status, &active); err != nil {
			return nil, fmt.Errorf("reading active time: %w", err)
		}

		if Status(status) == StatusInProgress {
			active += int64(t.Sub(parseTime(ts)).Seconds())
		}

		out[id] = active
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reading active time: %w", err)
	}

	return out, nil
}
