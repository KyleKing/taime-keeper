package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// EnsureProject creates the project row on first use, with prefix, and
// answers it. With override, a non-empty prefix replaces the stored one.
func (s *Store) EnsureProject(ctx context.Context, key, prefix string, override bool) (Project, error) {
	var p Project

	err := s.tx(ctx, func(tx *sql.Tx) error {
		var created string

		err := tx.QueryRowContext(ctx, `SELECT prefix, created_at, workspace FROM projects WHERE key = ?`, key).
			Scan(&p.Prefix, &created, &p.Workspace)

		switch {
		case errors.Is(err, sql.ErrNoRows):
			if prefix == "" {
				prefix = "tk"
			}

			p = Project{Key: key, Prefix: prefix, CreatedAt: s.Now()}

			_, err = tx.ExecContext(ctx, `INSERT INTO projects(key, prefix, created_at) VALUES (?, ?, ?)`,
				key, prefix, formatTime(p.CreatedAt))
			if err != nil {
				return fmt.Errorf("creating project: %w", err)
			}

			return nil
		case err != nil:
			return fmt.Errorf("reading project: %w", err)
		}

		p.Key, p.CreatedAt = key, parseTime(created)
		if override && prefix != "" && prefix != p.Prefix {
			p.Prefix = prefix
			if _, err := tx.ExecContext(ctx, `UPDATE projects SET prefix = ? WHERE key = ?`, prefix, key); err != nil {
				return fmt.Errorf("updating prefix: %w", err)
			}
		}

		return nil
	})

	return p, err
}

// NewIssue holds the fields a caller sets on create.
type NewIssue struct {
	EstActiveMin *int
	EstWaitMin   *int
	Project      string
	Title        string
	Description  string
	Acceptance   string
	Notes        string
	EstBasis     string
	Parent       string
	Due          string
	Repo         string
	Type         Type
	Labels       []string
	BlockedBy    []string
	Priority     int
}

const idAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"

func randomSuffix(r io.Reader, n int) (string, error) {
	var b strings.Builder

	for range n {
		v, err := rand.Int(r, big.NewInt(int64(len(idAlphabet))))
		if err != nil {
			return "", fmt.Errorf("generating id: %w", err)
		}

		b.WriteByte(idAlphabet[v.Int64()])
	}

	return b.String(), nil
}

// newID answers an unused id of the form prefix-xxxx, growing the random part
// on collision as beads does.
func (s *Store) newID(ctx context.Context, tx *sql.Tx, prefix string) (string, error) {
	for n := 4; n <= 10; n++ {
		suffix, err := randomSuffix(s.ids, n)
		if err != nil {
			return "", err
		}

		id := prefix + "-" + suffix

		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM issues WHERE id = ?`, id).Scan(&exists); err != nil {
			return "", fmt.Errorf("checking id: %w", err)
		}

		if exists == 0 {
			return id, nil
		}
	}

	return "", fmt.Errorf("%w: could not find a free id", ErrInvalid)
}

// CreateIssue inserts an issue with its parent, blockers, and labels in one
// transaction and records a created event.
func (s *Store) CreateIssue(ctx context.Context, actor string, in NewIssue) (Issue, error) {
	if strings.TrimSpace(in.Title) == "" {
		return Issue{}, fmt.Errorf("%w: title is required", ErrInvalid)
	}

	if in.Type == "" {
		in.Type = TypeGoal
	}

	var id string

	err := s.tx(ctx, func(tx *sql.Tx) error {
		var prefix string
		err := tx.QueryRowContext(ctx, `SELECT prefix FROM projects WHERE key = ?`, in.Project).Scan(&prefix)
		if err != nil {
			return fmt.Errorf("reading project %q: %w", in.Project, err)
		}

		if id, err = s.newID(ctx, tx, prefix); err != nil {
			return err
		}

		now := formatTime(s.Now())

		_, err = tx.ExecContext(ctx, `INSERT INTO issues(id, project, title, description, acceptance_criteria,
			notes, priority, issue_type, est_active_min, est_wait_min, est_basis, state_since, created_at,
			created_by, updated_at, due, repo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.Project, in.Title, in.Description, in.Acceptance, in.Notes, in.Priority, string(in.Type),
			intPtr(in.EstActiveMin), intPtr(in.EstWaitMin), in.EstBasis, now, now, actor, now, in.Due, in.Repo)
		if err != nil {
			return fmt.Errorf("inserting issue: %w", err)
		}

		if err := s.event(ctx, tx, in.Project, id, actor, "created", "", in.Title, nil); err != nil {
			return err
		}

		if in.EstActiveMin != nil || in.EstWaitMin != nil {
			if err := s.event(ctx, tx, in.Project, id, actor, "estimated", "",
				fmtEstimate(in.EstActiveMin, in.EstWaitMin), map[string]any{"basis": in.EstBasis}); err != nil {
				return err
			}
		}

		return s.attachOnCreate(ctx, tx, actor, id, in)
	})
	if err != nil {
		return Issue{}, err
	}

	return s.GetIssue(ctx, id)
}

func (s *Store) attachOnCreate(ctx context.Context, tx *sql.Tx, actor, id string, in NewIssue) error {
	if in.Parent != "" {
		if err := s.insertDep(ctx, tx, actor, id, in.Parent, DepParentChild); err != nil {
			return err
		}
	}

	for _, b := range in.BlockedBy {
		if err := s.insertDep(ctx, tx, actor, id, b, DepBlocks); err != nil {
			return err
		}
	}

	for _, l := range in.Labels {
		if err := s.insertLabel(ctx, tx, actor, id, l); err != nil {
			return err
		}
	}

	return nil
}

func intPtr(v *int) any {
	if v == nil {
		return nil
	}

	return *v
}

func fmtEstimate(active, wait *int) string {
	f := func(v *int) string {
		if v == nil {
			return "-"
		}

		return fmt.Sprintf("%dm", *v)
	}

	return "active=" + f(active) + " wait=" + f(wait)
}

const issueColumns = `id, project, title, description, acceptance_criteria, notes, status, wait_on, priority,
	issue_type, assignee, worktree, branch, est_active_min, est_wait_min, est_basis, active_sec, wait_sec,
	state_since, created_at, created_by, updated_at, started_at, closed_at, close_reason, due, until, handoff,
	repo, (SELECT depends_on_id FROM dependencies d WHERE d.issue_id = issues.id AND d.type = 'parent-child' LIMIT 1)`

type scanner interface{ Scan(dest ...any) error }

func scanIssue(row scanner) (Issue, error) {
	var (
		i                            Issue
		status, typ                  string
		estActive, estWait           sql.NullInt64
		stateSince, created, updated string
		started, closed, parent      sql.NullString
		handoff                      string
	)

	err := row.Scan(&i.ID, &i.Project, &i.Title, &i.Description, &i.Acceptance, &i.Notes, &status, &i.WaitOn,
		&i.Priority, &typ, &i.Assignee, &i.Worktree, &i.Branch, &estActive, &estWait, &i.EstBasis,
		&i.ActiveSec, &i.WaitSec, &stateSince, &created, &i.CreatedBy, &updated, &started, &closed,
		&i.CloseReason, &i.Due, &i.Until, &handoff, &i.Repo, &parent)
	if err != nil {
		return Issue{}, err //nolint:wrapcheck // callers wrap with the query's context
	}

	if handoff != "" {
		i.Handoff = &Handoff{}
		if err := json.Unmarshal([]byte(handoff), i.Handoff); err != nil {
			return Issue{}, fmt.Errorf("reading handoff of %s: %w", i.ID, err)
		}
	}

	i.Status, i.Type = Status(status), Type(typ)
	i.StateSince, i.CreatedAt, i.UpdatedAt = parseTime(stateSince), parseTime(created), parseTime(updated)
	i.StartedAt, i.ClosedAt = parseNullTime(started), parseNullTime(closed)
	i.Parent = parent.String

	if estActive.Valid {
		v := int(estActive.Int64)
		i.EstActiveMin = &v
	}

	if estWait.Valid {
		v := int(estWait.Int64)
		i.EstWaitMin = &v
	}

	return i, nil
}

// ResolveID answers the full id for a user-typed reference: an exact id, a
// bare suffix within the project ("a3f" for "tk-a3f"), or the issue that links
// a PR named "repo#N", "owner/repo#N", or by URL.
func (s *Store) ResolveID(ctx context.Context, project, ref string) (string, error) {
	ref = strings.TrimSpace(ref)

	var id string

	err := s.db.QueryRowContext(ctx, `SELECT id FROM issues WHERE id = ?`, ref).Scan(&id)
	if err == nil {
		return id, nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("resolving %q: %w", ref, err)
	}

	if id, ok, err := s.resolvePR(ctx, project, ref); ok || err != nil {
		return id, err
	}

	rows, err := s.db.QueryContext(ctx, `SELECT id FROM issues WHERE project = ? AND id LIKE ?`, project, "%-"+ref)
	if err != nil {
		return "", fmt.Errorf("resolving %q: %w", ref, err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var matches []string

	for rows.Next() {
		if err := rows.Scan(&id); err != nil {
			return "", fmt.Errorf("resolving %q: %w", ref, err)
		}

		matches = append(matches, id)
	}

	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("resolving %q: %w", ref, err)
	}

	switch len(matches) {
	case 0:
		return "", fmt.Errorf("issue %q: %w", ref, ErrNotFound)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("%w: %q matches %v", ErrInvalid, ref, matches)
	}
}

var prRefRE = regexp.MustCompile(`^(?:https://github\.com/([\w.-]+)/([\w.-]+)/pull/|(?:([\w.-]+)/)?([\w.-]+)#)(\d+)$`)

// resolvePR finds the issue in project that links the PR ref names, preferring one still open.
// It answers false when ref does not name a PR.
func (s *Store) resolvePR(ctx context.Context, project, ref string) (string, bool, error) {
	m := prRefRE.FindStringSubmatch(ref)
	if m == nil {
		return "", false, nil
	}

	owner, repo := m[1], m[2]
	if repo == "" {
		owner, repo = m[3], m[4]
	}

	suffix := "/" + repo + "/pull/" + m[5]
	if owner != "" {
		suffix = "/" + owner + suffix
	}

	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT i.id, i.status FROM links l JOIN issues i ON i.id = l.issue_id
		WHERE i.project = ? AND l.kind = 'pr' AND lower(l.url) LIKE ? ORDER BY i.id`,
		project, "%"+strings.ToLower(suffix))
	if err != nil {
		return "", false, fmt.Errorf("resolving %q: %w", ref, err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var open, closed []string

	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			return "", false, fmt.Errorf("resolving %q: %w", ref, err)
		}

		if status == string(StatusClosed) {
			closed = append(closed, id)
		} else {
			open = append(open, id)
		}
	}

	if err := rows.Err(); err != nil {
		return "", false, fmt.Errorf("resolving %q: %w", ref, err)
	}

	matches := open
	if len(matches) == 0 {
		matches = closed
	}

	switch len(matches) {
	case 0:
		return "", false, nil
	case 1:
		return matches[0], true, nil
	default:
		return "", false, fmt.Errorf("%w: %q matches %v", ErrInvalid, ref, matches)
	}
}

// GetIssue answers one issue with its labels, dependencies, links, and
// comments loaded.
func (s *Store) GetIssue(ctx context.Context, id string) (Issue, error) {
	i, err := scanIssue(s.db.QueryRowContext(ctx, `SELECT `+issueColumns+` FROM issues WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Issue{}, fmt.Errorf("issue %q: %w", id, ErrNotFound)
	}

	if err != nil {
		return Issue{}, fmt.Errorf("reading issue %q: %w", id, err)
	}

	if err := s.loadRelations(ctx, &i); err != nil {
		return Issue{}, err
	}

	return i, nil
}

// Filter narrows ListIssues. Zero values match everything.
type Filter struct {
	Project  string // empty means every project
	Type     Type
	Label    string
	Parent   string
	Assignee string
	Statuses []Status
}

// ListIssues answers issues matching f, ordered by priority then age, with
// labels loaded.
func (s *Store) ListIssues(ctx context.Context, f Filter) ([]Issue, error) {
	var (
		where []string
		args  []any
	)

	if f.Project != "" {
		where, args = append(where, "project = ?"), append(args, f.Project)
	}

	if f.Type != "" {
		where, args = append(where, "issue_type = ?"), append(args, string(f.Type))
	}

	if f.Assignee != "" {
		where, args = append(where, "assignee = ?"), append(args, f.Assignee)
	}

	if f.Label != "" {
		where, args = append(where, "id IN (SELECT issue_id FROM labels WHERE label = ?)"), append(args, f.Label)
	}

	if f.Parent != "" {
		where = append(where,
			"id IN (SELECT issue_id FROM dependencies WHERE type = 'parent-child' AND depends_on_id = ?)")
		args = append(args, f.Parent)
	}

	if len(f.Statuses) > 0 {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(f.Statuses)), ",")
		where = append(where, "status IN ("+marks+")")

		for _, st := range f.Statuses {
			args = append(args, string(st))
		}
	}

	q := `SELECT ` + issueColumns + ` FROM issues`
	if len(where) > 0 {
		//nolint:gosec // G202: clauses are fixed strings; values are bound with ? placeholders
		q += " WHERE " + strings.Join(where, " AND ")
	}

	q += " ORDER BY priority, created_at, id"

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("listing issues: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []Issue

	for rows.Next() {
		i, err := scanIssue(rows)
		if err != nil {
			return nil, fmt.Errorf("listing issues: %w", err)
		}

		out = append(out, i)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing issues: %w", err)
	}

	return out, s.loadLabels(ctx, out)
}

// Patch holds optional field changes for UpdateIssue; nil means unchanged.
type Patch struct {
	Title       *string
	Description *string
	Acceptance  *string
	Notes       *string
	AppendNotes *string
	Priority    *int
	Type        *Type
	Assignee    *string
	Due         *string // YYYY-MM-DD, or empty to clear
}

// UpdateIssue applies p and records one updated event per changed field.
func (s *Store) UpdateIssue(ctx context.Context, actor, id string, p Patch) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		cur, err := scanIssue(tx.QueryRowContext(ctx, `SELECT `+issueColumns+` FROM issues WHERE id = ?`, id))
		if err != nil {
			return fmt.Errorf("reading issue %q: %w", id, err)
		}

		if p.AppendNotes != nil {
			joined := strings.TrimSpace(cur.Notes + "\n" + *p.AppendNotes)
			p.Notes = &joined
		}

		changes := []struct {
			val    *string
			column string
			old    string
		}{
			{p.Title, "title", cur.Title},
			{p.Description, "description", cur.Description},
			{p.Acceptance, "acceptance_criteria", cur.Acceptance},
			{p.Notes, "notes", cur.Notes},
			{p.Assignee, "assignee", cur.Assignee},
			{p.Due, "due", cur.Due},
		}
		if p.Type != nil {
			t := string(*p.Type)
			changes = append(changes, struct {
				val    *string
				column string
				old    string
			}{&t, "issue_type", string(cur.Type)})
		}

		if p.Priority != nil {
			pr := strconv.Itoa(*p.Priority)
			changes = append(changes, struct {
				val    *string
				column string
				old    string
			}{&pr, "priority", strconv.Itoa(cur.Priority)})
		}

		for _, c := range changes {
			if c.val == nil || *c.val == c.old {
				continue
			}

			// c.column comes from the fixed changes list above, never from input.
			//nolint:gosec // G202: fixed column name
			q := `UPDATE issues SET ` + c.column + ` = ?, updated_at = ? WHERE id = ?`
			if _, err := tx.ExecContext(ctx, q,
				*c.val, formatTime(s.Now()), id); err != nil {
				return fmt.Errorf("updating %s: %w", c.column, err)
			}

			if err := s.event(ctx, tx, cur.Project, id, actor, "updated", c.old, *c.val,
				map[string]any{"field": c.column}); err != nil {
				return err
			}
		}

		return nil
	})
}

// Transition describes a status change.
type Transition struct {
	Status   Status
	WaitOn   string // for waiting
	Until    string // for deferred: the trigger that reopens it; cleared on any other status
	Reason   string // close reason or free-form note
	Assignee string // set on in_progress when non-empty
	Worktree string
	Branch   string
}

// SetStatus moves an issue to a new status, folding the time spent in the old
// state into active_sec or wait_sec, and records the event.
func (s *Store) SetStatus(ctx context.Context, actor, id string, t Transition) (Issue, error) {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		cur, err := scanIssue(tx.QueryRowContext(ctx, `SELECT `+issueColumns+` FROM issues WHERE id = ?`, id))
		if err != nil {
			return fmt.Errorf("reading issue %q: %w", id, err)
		}

		return s.applyTransition(ctx, tx, actor, cur, t)
	})
	if err != nil {
		return Issue{}, err
	}

	return s.GetIssue(ctx, id)
}

func (s *Store) applyTransition(ctx context.Context, tx *sql.Tx, actor string, cur Issue, t Transition) error {
	now := s.Now()
	active, wait := cur.Elapsed(now)

	started := cur.StartedAt
	if t.Status == StatusInProgress && started == nil {
		started = &now
	}

	var closed *time.Time
	if t.Status == StatusClosed {
		closed = &now
	}

	waitOn := cur.WaitOn
	if t.Status == StatusWaiting {
		waitOn = t.WaitOn
	}

	assignee, worktree, branch := cur.Assignee, cur.Worktree, cur.Branch
	if t.Status == StatusInProgress && t.Assignee != "" {
		assignee, worktree, branch = t.Assignee, t.Worktree, t.Branch
	}

	until := ""
	if t.Status == StatusDeferred {
		until = t.Until
	}

	closeReason := cur.CloseReason
	if t.Status == StatusClosed {
		closeReason = t.Reason
	} else if cur.Status == StatusClosed {
		closeReason = ""
	}

	_, err := tx.ExecContext(ctx, `UPDATE issues SET status = ?, wait_on = ?, active_sec = ?, wait_sec = ?,
		state_since = ?, updated_at = ?, started_at = ?, closed_at = ?, close_reason = ?, assignee = ?,
		worktree = ?, branch = ?, until = ? WHERE id = ?`,
		string(t.Status), waitOn, active, wait, formatTime(now), formatTime(now), formatTimePtr(started),
		formatTimePtr(closed), closeReason, assignee, worktree, branch, until, cur.ID)
	if err != nil {
		return fmt.Errorf("updating status: %w", err)
	}

	return s.event(ctx, tx, cur.Project, cur.ID, actor, transitionKind(cur.Status, t.Status),
		string(cur.Status), string(t.Status), transitionData(&t, active, wait))
}

// transitionKind names the event recorded for a move from one status to another.
func transitionKind(from, to Status) string {
	switch {
	case to == StatusClosed:
		return "closed"
	case from == StatusClosed:
		return "reopened"
	case to == StatusInProgress:
		return "claimed"
	default:
		return "status"
	}
}

// transitionData is the event payload for a status change.
func transitionData(t *Transition, active, wait int64) map[string]any {
	data := map[string]any{"active_sec": active, "wait_sec": wait}
	if t.Status == StatusWaiting && t.WaitOn != "" {
		data["wait_on"] = t.WaitOn
	}

	if t.Reason != "" {
		data["reason"] = t.Reason
	}

	if t.Status == StatusDeferred && t.Until != "" {
		data["until"] = t.Until
	}

	if t.Worktree != "" {
		data["worktree"], data["branch"] = t.Worktree, t.Branch
	}

	return data
}

// SetEstimate replaces the issue's estimate. Nil keeps that half unchanged.
func (s *Store) SetEstimate(ctx context.Context, actor, id string, active, wait *int, basis string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		cur, err := scanIssue(tx.QueryRowContext(ctx, `SELECT `+issueColumns+` FROM issues WHERE id = ?`, id))
		if err != nil {
			return fmt.Errorf("reading issue %q: %w", id, err)
		}

		if active == nil {
			active = cur.EstActiveMin
		}

		if wait == nil {
			wait = cur.EstWaitMin
		}

		if basis == "" {
			basis = cur.EstBasis
		}

		_, err = tx.ExecContext(ctx, `UPDATE issues SET est_active_min = ?, est_wait_min = ?, est_basis = ?,
			updated_at = ? WHERE id = ?`, intPtr(active), intPtr(wait), basis, formatTime(s.Now()), id)
		if err != nil {
			return fmt.Errorf("updating estimate: %w", err)
		}

		a, w := cur.Elapsed(s.Now())

		return s.event(ctx, tx, cur.Project, id, actor, "estimated",
			fmtEstimate(cur.EstActiveMin, cur.EstWaitMin), fmtEstimate(active, wait),
			map[string]any{"basis": basis, "elapsed_active_sec": a, "elapsed_wait_sec": w, "status": cur.Status})
	})
}
