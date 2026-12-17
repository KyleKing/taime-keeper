package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Reservation sets a checkout aside for a person, so no agent claims work in it.
type Reservation struct {
	CreatedAt time.Time `json:"created_at"`
	Path      string    `json:"path"`
	Person    string    `json:"person"`
	Reason    string    `json:"reason,omitempty"`
	Until     string    `json:"until,omitempty"` // local YYYY-MM-DD; empty holds until released
}

// Reserve sets path aside for a person, replacing any earlier reservation of it.
func (s *Store) Reserve(ctx context.Context, actor, project string, r Reservation) error {
	if r.Path == "" || r.Person == "" {
		return fmt.Errorf("%w: a reservation needs a path and a person", ErrInvalid)
	}

	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO reservations(path, person, reason, until, created_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT(path) DO UPDATE SET person = excluded.person,
			reason = excluded.reason, until = excluded.until, created_at = excluded.created_at`,
			r.Path, r.Person, r.Reason, r.Until, formatTime(s.Now()))
		if err != nil {
			return fmt.Errorf("reserving %s: %w", r.Path, err)
		}

		return s.event(ctx, tx, project, "", actor, "reserved", "", r.Path,
			map[string]any{"person": r.Person, "reason": r.Reason, "until": r.Until})
	})
}

// Unreserve lifts the reservation on path and answers whether there was one.
func (s *Store) Unreserve(ctx context.Context, actor, project, path string) (bool, error) {
	var found bool

	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM reservations WHERE path = ?`, path)
		if err != nil {
			return fmt.Errorf("lifting reservation on %s: %w", path, err)
		}

		n, _ := res.RowsAffected() //nolint:errcheck // sqlite always reports rows affected
		if found = n > 0; !found {
			return nil
		}

		return s.event(ctx, tx, project, "", actor, "unreserved", path, "", nil)
	})

	return found, err
}

// Reservations answers every reservation, ordered by path.
func (s *Store) Reservations(ctx context.Context) ([]Reservation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, person, reason, until, created_at FROM reservations
		ORDER BY path`)
	if err != nil {
		return nil, fmt.Errorf("listing reservations: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []Reservation

	for rows.Next() {
		var (
			r       Reservation
			created string
		)

		if err := rows.Scan(&r.Path, &r.Person, &r.Reason, &r.Until, &created); err != nil {
			return nil, fmt.Errorf("listing reservations: %w", err)
		}

		r.CreatedAt = parseTime(created)
		out = append(out, r)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing reservations: %w", err)
	}

	return out, nil
}
