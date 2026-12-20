package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kyleking/aragonite/transcript"
)

// TranscriptFile is what the index remembers of a transcript file, to tell whether it grew.
type TranscriptFile struct {
	ModTime time.Time
	Path    string
	Size    int64
}

// TranscriptSession is one indexed transcript: the file it came from and the facts derived from it.
type TranscriptSession struct {
	File   TranscriptFile
	Record transcript.Record
}

// TranscriptPRLink is a PR attached to a tk issue that a session's transcript or claim points at.
type TranscriptPRLink struct {
	URL     string
	IssueID string
}

// TranscriptFiles answers the files already indexed, keyed by path.
func (s *Store) TranscriptFiles(ctx context.Context) (map[string]TranscriptFile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, size, mtime_ns FROM transcript_sessions`)
	if err != nil {
		return nil, fmt.Errorf("listing indexed transcripts: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	out := map[string]TranscriptFile{}

	for rows.Next() {
		var (
			f     TranscriptFile
			mtime int64
		)

		if err := rows.Scan(&f.Path, &f.Size, &mtime); err != nil {
			return nil, fmt.Errorf("listing indexed transcripts: %w", err)
		}

		f.ModTime = time.Unix(0, mtime)
		out[f.Path] = f
	}

	return out, rows.Err() //nolint:wrapcheck // sqlite cursor error
}

// SaveTranscript replaces what the index holds for f.Path with rec.
func (s *Store) SaveTranscript(ctx context.Context, f TranscriptFile, rec *transcript.Record) error {
	blob, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encoding session record: %w", err)
	}

	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO transcript_sessions(path, session_id, size, mtime_ns, cwd,
			started_at, ended_at, tool_calls, failures, retries, record) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(path) DO UPDATE SET session_id = excluded.session_id, size = excluded.size,
			mtime_ns = excluded.mtime_ns, cwd = excluded.cwd, started_at = excluded.started_at,
			ended_at = excluded.ended_at, tool_calls = excluded.tool_calls, failures = excluded.failures,
			retries = excluded.retries, record = excluded.record`,
			f.Path, rec.SessionID, f.Size, f.ModTime.UnixNano(), rec.Cwd, formatTime(rec.Start), formatTime(rec.End),
			rec.TotalToolCalls(), rec.Failures, rec.Retries, string(blob))
		if err != nil {
			return fmt.Errorf("saving session record: %w", err)
		}

		if _, err := tx.ExecContext(ctx, `DELETE FROM transcript_refs WHERE path = ?`, f.Path); err != nil {
			return fmt.Errorf("replacing session refs: %w", err)
		}

		return insertTranscriptRefs(ctx, tx, f.Path, rec)
	})
}

func insertTranscriptRefs(ctx context.Context, tx *sql.Tx, path string, rec *transcript.Record) error {
	add := func(kind, ref, rule string) error {
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO transcript_refs(path, kind, ref, rule)
			VALUES (?, ?, ?, ?)`, path, kind, ref, rule)
		if err != nil {
			return fmt.Errorf("saving session ref: %w", err)
		}

		return nil
	}

	for _, pr := range rec.PRs {
		if err := add("pr", pr.URL, string(pr.Rule)); err != nil {
			return err
		}
	}

	for _, branch := range rec.Branches {
		if err := add("branch", branch, ""); err != nil {
			return err
		}
	}

	for _, sha := range rec.Commits {
		if err := add("commit", sha, ""); err != nil {
			return err
		}
	}

	return nil
}

const transcriptColumns = `path, size, mtime_ns, record`

func scanTranscript(row scanner) (TranscriptSession, error) {
	var (
		ts    TranscriptSession
		mtime int64
		blob  string
	)

	if err := row.Scan(&ts.File.Path, &ts.File.Size, &mtime, &blob); err != nil {
		return TranscriptSession{}, err //nolint:wrapcheck // callers wrap with the query's context
	}

	ts.File.ModTime = time.Unix(0, mtime)

	if err := json.Unmarshal([]byte(blob), &ts.Record); err != nil {
		return TranscriptSession{}, fmt.Errorf("decoding session record: %w", err)
	}

	return ts, nil
}

// TranscriptSessions answers indexed sessions that ended at or after since, most recent first.
func (s *Store) TranscriptSessions(ctx context.Context, since time.Time) ([]TranscriptSession, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+transcriptColumns+` FROM transcript_sessions
		WHERE ended_at >= ? ORDER BY ended_at DESC, path`, formatTime(since))
	if err != nil {
		return nil, fmt.Errorf("listing session records: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []TranscriptSession

	for rows.Next() {
		ts, err := scanTranscript(rows)
		if err != nil {
			return nil, fmt.Errorf("listing session records: %w", err)
		}

		out = append(out, ts)
	}

	return out, rows.Err() //nolint:wrapcheck // sqlite cursor error
}

// GetTranscriptSession answers the newest record whose session id starts with prefix.
func (s *Store) GetTranscriptSession(ctx context.Context, prefix string) (TranscriptSession, error) {
	ts, err := scanTranscript(s.db.QueryRowContext(ctx, `SELECT `+transcriptColumns+` FROM transcript_sessions
		WHERE session_id LIKE ? ESCAPE '\' ORDER BY ended_at DESC LIMIT 1`, likePrefix(prefix)))
	if errors.Is(err, sql.ErrNoRows) {
		return TranscriptSession{}, fmt.Errorf("session record %q: %w", prefix, ErrNotFound)
	}

	if err != nil {
		return TranscriptSession{}, fmt.Errorf("reading session record: %w", err)
	}

	return ts, nil
}

func likePrefix(prefix string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix) + "%"
}

const prLinkQuery = `SELECT DISTINCT l.url, l.issue_id FROM links l JOIN issues i ON i.id = l.issue_id
	WHERE l.kind = 'pr' AND `

// SessionPRLinks answers the PR links on issues that session claimed or linked them to.
func (s *Store) SessionPRLinks(ctx context.Context, session string) ([]TranscriptPRLink, error) {
	return s.prLinks(ctx, prLinkQuery+`(l.created_by = ?1 OR i.assignee = ?1) ORDER BY l.url, l.issue_id`, session)
}

// BranchPRLinks answers the PR links on issues whose branch is one of branches.
func (s *Store) BranchPRLinks(ctx context.Context, branches []string) ([]TranscriptPRLink, error) {
	if len(branches) == 0 {
		return nil, nil
	}

	blob, err := json.Marshal(branches)
	if err != nil {
		return nil, fmt.Errorf("encoding branches: %w", err)
	}

	return s.prLinks(ctx, prLinkQuery+`i.branch IN (SELECT value FROM json_each(?)) ORDER BY l.url, l.issue_id`,
		string(blob))
}

func (s *Store) prLinks(ctx context.Context, query string, args ...any) ([]TranscriptPRLink, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing PR links: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor

	var out []TranscriptPRLink

	for rows.Next() {
		var l TranscriptPRLink
		if err := rows.Scan(&l.URL, &l.IssueID); err != nil {
			return nil, fmt.Errorf("listing PR links: %w", err)
		}

		out = append(out, l)
	}

	return out, rows.Err() //nolint:wrapcheck // sqlite cursor error
}
