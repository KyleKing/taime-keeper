package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// AddDep records that issueID depends on dependsOn.
func (s *Store) AddDep(ctx context.Context, actor, issueID, dependsOn string, typ DepType) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return s.insertDep(ctx, tx, actor, issueID, dependsOn, typ) })
}

func (s *Store) insertDep(ctx context.Context, tx *sql.Tx, actor, issueID, dependsOn string, typ DepType) error {
	if issueID == dependsOn {
		return fmt.Errorf("%w: %s cannot depend on itself", ErrInvalid, issueID)
	}

	var project string
	if err := tx.QueryRowContext(ctx, `SELECT project FROM issues WHERE id = ?`, dependsOn).Scan(&project); err != nil {
		return fmt.Errorf("dependency target %q: %w", dependsOn, ErrNotFound)
	}

	if typ == DepBlocks || typ == DepParentChild {
		cyclic, err := reaches(ctx, tx, dependsOn, issueID)
		if err != nil {
			return err
		}

		if cyclic {
			return fmt.Errorf("%w: %s -> %s would create a cycle", ErrInvalid, issueID, dependsOn)
		}
	}

	if typ == DepParentChild {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM dependencies WHERE issue_id = ? AND type = 'parent-child'`, issueID); err != nil {
			return fmt.Errorf("replacing parent: %w", err)
		}
	}

	_, err := tx.ExecContext(ctx, `INSERT INTO dependencies(issue_id, depends_on_id, type, created_at, created_by)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT(issue_id, depends_on_id) DO UPDATE SET type = excluded.type`,
		issueID, dependsOn, string(typ), formatTime(s.Now()), actor)
	if err != nil {
		return fmt.Errorf("adding dependency: %w", err)
	}

	return s.event(ctx, tx, project, issueID, actor, "dep_added", "", dependsOn, map[string]any{"type": typ})
}

// reaches reports whether from transitively depends on to through blocking
// edges, which is what a new edge to->from would turn into a cycle.
func reaches(ctx context.Context, tx *sql.Tx, from, to string) (bool, error) {
	var n int

	err := tx.QueryRowContext(ctx, `WITH RECURSIVE r(id) AS (
		SELECT ? UNION
		SELECT d.depends_on_id FROM dependencies d JOIN r ON d.issue_id = r.id
		WHERE d.type IN ('blocks', 'parent-child'))
		SELECT count(*) FROM r WHERE id = ?`, from, to).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("checking for cycles: %w", err)
	}

	return n > 0, nil
}

// RemoveDep deletes the edge from issueID to dependsOn.
func (s *Store) RemoveDep(ctx context.Context, actor, issueID, dependsOn string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var project string
		err := tx.QueryRowContext(ctx, `SELECT project FROM issues WHERE id = ?`, issueID).Scan(&project)
		if err != nil {
			return fmt.Errorf("issue %q: %w", issueID, ErrNotFound)
		}

		res, err := tx.ExecContext(ctx, `DELETE FROM dependencies WHERE issue_id = ? AND depends_on_id = ?`,
			issueID, dependsOn)
		if err != nil {
			return fmt.Errorf("removing dependency: %w", err)
		}

		if n, _ := res.RowsAffected(); n == 0 { //nolint:errcheck // sqlite always reports rows affected
			return fmt.Errorf("dependency %s -> %s: %w", issueID, dependsOn, ErrNotFound)
		}

		return s.event(ctx, tx, project, issueID, actor, "dep_removed", dependsOn, "", nil)
	})
}

// Deps answers every dependency whose source issue is in project.
func (s *Store) Deps(ctx context.Context, project string) ([]Dep, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.issue_id, d.depends_on_id, d.type, d.created_at, d.created_by
		FROM dependencies d JOIN issues i ON i.id = d.issue_id WHERE ? = '' OR i.project = ?
		ORDER BY d.created_at`, project, project)
	if err != nil {
		return nil, fmt.Errorf("listing dependencies: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []Dep

	for rows.Next() {
		var (
			d            Dep
			typ, created string
		)

		if err := rows.Scan(&d.IssueID, &d.DependsOnID, &typ, &created, &d.CreatedBy); err != nil {
			return nil, fmt.Errorf("listing dependencies: %w", err)
		}

		d.Type, d.CreatedAt = DepType(typ), parseTime(created)
		out = append(out, d)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing dependencies: %w", err)
	}

	return out, nil
}

// AddLabel tags an issue.
func (s *Store) AddLabel(ctx context.Context, actor, issueID, label string) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return s.insertLabel(ctx, tx, actor, issueID, label) })
}

func (s *Store) insertLabel(ctx context.Context, tx *sql.Tx, actor, issueID, label string) error {
	label = strings.TrimSpace(label)
	if label == "" {
		return nil
	}

	project, err := issueProject(ctx, tx, issueID)
	if err != nil {
		return err
	}

	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO labels(issue_id, label) VALUES (?, ?)`, issueID, label)
	if err != nil {
		return fmt.Errorf("adding label: %w", err)
	}

	if n, _ := res.RowsAffected(); n == 0 { //nolint:errcheck // sqlite always reports rows affected
		return nil
	}

	return s.event(ctx, tx, project, issueID, actor, "label_added", "", label, nil)
}

// RemoveLabel untags an issue.
func (s *Store) RemoveLabel(ctx context.Context, actor, issueID, label string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		project, err := issueProject(ctx, tx, issueID)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM labels WHERE issue_id = ? AND label = ?`, issueID, label)
		if err != nil {
			return fmt.Errorf("removing label: %w", err)
		}

		return s.event(ctx, tx, project, issueID, actor, "label_removed", label, "", nil)
	})
}

// ErrInvalidLink is returned for a link whose URL cannot be what its kind says.
var ErrInvalidLink = errors.New("invalid link")

var githubPRPath = regexp.MustCompile(`^/[\w.-]+/[\w.-]+/pull/\d+(?:/.*)?$`)

// ValidateLink rejects a GitHub URL of kind pr that is not github.com/<owner>/<repo>/pull/<n>, because
// auto-close reads PR state through that shape.
func ValidateLink(l Link) error {
	u, err := url.Parse(l.URL)
	if err != nil || l.Kind != "pr" || u.Host != "github.com" || githubPRPath.MatchString(u.Path) {
		return nil //nolint:nilerr // an unparsable URL is not a GitHub PR link
	}

	return fmt.Errorf("%w: %q is not github.com/<owner>/<repo>/pull/<n>; remove a link already attached with "+
		"tk update <id> --unlink <url>", ErrInvalidLink, l.URL)
}

// RemoveLink detaches a URL from an issue and reports whether it was attached.
func (s *Store) RemoveLink(ctx context.Context, actor, issueID, linkURL string) (bool, error) {
	var found bool

	err := s.tx(ctx, func(tx *sql.Tx) error {
		project, err := issueProject(ctx, tx, issueID)
		if err != nil {
			return err
		}

		res, err := tx.ExecContext(ctx, `DELETE FROM links WHERE issue_id = ? AND url = ?`, issueID, linkURL)
		if err != nil {
			return fmt.Errorf("removing link: %w", err)
		}

		if n, _ := res.RowsAffected(); n == 0 { //nolint:errcheck // sqlite always reports rows affected
			return nil
		}

		found = true

		return s.event(ctx, tx, project, issueID, actor, "unlinked", linkURL, "", nil)
	})

	return found, err
}

// AddLink attaches a URL to an issue; re-adding a URL updates its kind and
// title. It reports whether the link is new.
func (s *Store) AddLink(ctx context.Context, actor, issueID string, l Link) (bool, error) {
	var added bool

	err := s.tx(ctx, func(tx *sql.Tx) error {
		project, err := issueProject(ctx, tx, issueID)
		if err != nil {
			return err
		}

		added, err = s.insertLink(ctx, tx, actor, project, issueID, l)

		return err
	})

	return added, err
}

// insertLink upserts a link and reports whether it is new; only a new link
// records a linked event.
func (s *Store) insertLink(ctx context.Context, tx *sql.Tx, actor, project, issueID string, l Link) (bool, error) {
	if err := ValidateLink(l); err != nil {
		return false, err
	}

	res, err := tx.ExecContext(ctx, `INSERT INTO links(issue_id, kind, url, title, created_at, created_by)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(issue_id, url) DO NOTHING`,
		issueID, l.Kind, l.URL, l.Title, formatTime(s.Now()), actor)
	if err != nil {
		return false, fmt.Errorf("adding link: %w", err)
	}

	if n, _ := res.RowsAffected(); n > 0 { //nolint:errcheck // sqlite always reports rows affected
		return true, s.event(ctx, tx, project, issueID, actor, "linked", "", l.URL, map[string]any{"kind": l.Kind})
	}

	_, err = tx.ExecContext(ctx, `UPDATE links SET kind = ?, title = CASE WHEN ? = '' THEN title ELSE ? END
		WHERE issue_id = ? AND url = ?`, l.Kind, l.Title, l.Title, issueID, l.URL)
	if err != nil {
		return false, fmt.Errorf("updating link: %w", err)
	}

	return false, nil
}

// AddComment appends a note to an issue.
func (s *Store) AddComment(ctx context.Context, actor, issueID, text string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		project, err := issueProject(ctx, tx, issueID)
		if err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `INSERT INTO comments(issue_id, author, text, created_at) VALUES (?, ?, ?, ?)`,
			issueID, actor, text, formatTime(s.Now())); err != nil {
			return fmt.Errorf("adding comment: %w", err)
		}

		return s.event(ctx, tx, project, issueID, actor, "commented", "", text, nil)
	})
}

func issueProject(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	var project string
	if err := tx.QueryRowContext(ctx, `SELECT project FROM issues WHERE id = ?`, id).Scan(&project); err != nil {
		return "", fmt.Errorf("issue %q: %w", id, ErrNotFound)
	}

	return project, nil
}

func (s *Store) loadRelations(ctx context.Context, i *Issue) error {
	labels, err := s.labelsFor(ctx, i.ID)
	if err != nil {
		return err
	}

	i.Labels = labels

	deps, err := s.Deps(ctx, i.Project)
	if err != nil {
		return err
	}

	for _, d := range deps {
		if d.IssueID == i.ID {
			i.Deps = append(i.Deps, d)
		}
	}

	if i.Links, err = s.links(ctx, i.ID); err != nil {
		return err
	}

	i.Comments, err = s.comments(ctx, i.ID)

	return err
}

func (s *Store) labelsFor(ctx context.Context, id string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT label FROM labels WHERE issue_id = ? ORDER BY label`, id)
	if err != nil {
		return nil, fmt.Errorf("listing labels: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []string

	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			return nil, fmt.Errorf("listing labels: %w", err)
		}

		out = append(out, l)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing labels: %w", err)
	}

	return out, nil
}

// loadLabels fills Labels on each issue in place.
func (s *Store) loadLabels(ctx context.Context, issues []Issue) error {
	for k := range issues {
		labels, err := s.labelsFor(ctx, issues[k].ID)
		if err != nil {
			return err
		}

		issues[k].Labels = labels
	}

	return nil
}

func (s *Store) links(ctx context.Context, id string) ([]Link, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT kind, url, title, created_at, created_by FROM links WHERE issue_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("listing links: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []Link

	for rows.Next() {
		var (
			l       Link
			created string
		)

		if err := rows.Scan(&l.Kind, &l.URL, &l.Title, &created, &l.CreatedBy); err != nil {
			return nil, fmt.Errorf("listing links: %w", err)
		}

		l.CreatedAt = parseTime(created)
		out = append(out, l)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing links: %w", err)
	}

	return out, nil
}

func (s *Store) comments(ctx context.Context, id string) ([]Comment, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, author, text, created_at FROM comments WHERE issue_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("listing comments: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []Comment

	for rows.Next() {
		var (
			c       Comment
			created string
		)

		if err := rows.Scan(&c.ID, &c.Author, &c.Text, &created); err != nil {
			return nil, fmt.Errorf("listing comments: %w", err)
		}

		c.CreatedAt = parseTime(created)
		out = append(out, c)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing comments: %w", err)
	}

	return out, nil
}
