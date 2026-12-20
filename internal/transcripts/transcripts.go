// Package transcripts keeps a derived record of every Claude Code session under ~/.claude/projects.
// It reads only the facts transcript.ReadRecord names and stores nothing else from a transcript.
package transcripts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/kyleking/aragonite/transcript"

	"github.com/kyleking/taime-keeper/internal/store"
)

// readers is how many transcripts are read at once.
const readers = 4

// Rules that match a session to a PR, in addition to the transcript rules (transcript.PRCreated, transcript.PRSeen).
const (
	RuleBranch = "branch"
	RuleTKLink = "tk-link"
)

// Result counts what one Index run did.
type Result struct {
	// Seen is every transcript found, Read the ones new or changed since the last run.
	Seen int
	Read int
}

// Root answers where Claude Code keeps its transcripts: $CLAUDE_CONFIG_DIR/projects, else ~/.claude/projects.
func Root(getenv func(string) string) (string, error) {
	if dir := getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "projects"), nil
	}

	home := getenv("HOME")
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return "", fmt.Errorf("locating home directory: %w", err)
		}
	}

	return filepath.Join(home, ".claude", "projects"), nil
}

type job struct {
	file store.TranscriptFile
}

type done struct {
	file store.TranscriptFile
	err  error
	rec  transcript.Record
}

// Index reads each transcript under root that is new or whose size or modification time differs from
// the indexed one, and saves its record. A transcript that fails to read does not stop the others,
// and the failures come back joined.
func Index(ctx context.Context, st *store.Store, root string) (Result, error) {
	paths, err := filepath.Glob(filepath.Join(root, "*", "*.jsonl"))
	if err != nil {
		return Result{}, fmt.Errorf("searching %s: %w", root, err)
	}

	known, err := st.TranscriptFiles(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("reading the index: %w", err)
	}

	res := Result{Seen: len(paths)}

	var stale []store.TranscriptFile

	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}

		f := store.TranscriptFile{Path: path, Size: info.Size(), ModTime: info.ModTime()}
		if old, ok := known[path]; ok && old.Size == f.Size && old.ModTime.Equal(f.ModTime) {
			continue
		}

		stale = append(stale, f)
	}

	slices.SortFunc(stale, func(a, b store.TranscriptFile) int { return strings.Compare(a.Path, b.Path) })

	var errs []error

	for d := range readAll(ctx, stale) {
		if d.err != nil {
			errs = append(errs, d.err)

			continue
		}

		if d.rec.SessionID == "" {
			d.rec.SessionID = strings.TrimSuffix(filepath.Base(d.file.Path), ".jsonl")
		}

		if err := st.SaveTranscript(ctx, d.file, &d.rec); err != nil {
			return res, errors.Join(append(errs, err)...)
		}

		res.Read++
	}

	return res, errors.Join(errs...)
}

func readAll(ctx context.Context, files []store.TranscriptFile) <-chan done {
	jobs := make(chan job)
	out := make(chan done)

	var wg sync.WaitGroup

	for range readers {
		wg.Go(func() {
			for j := range jobs {
				rec, err := transcript.ReadRecordFile(j.file.Path)
				if err != nil {
					err = fmt.Errorf("%s: %w", j.file.Path, err)
				}

				select {
				case out <- done{file: j.file, rec: rec, err: err}:
				case <-ctx.Done():
					return
				}
			}
		})
	}

	go func() {
		defer close(jobs)

		for _, f := range files {
			select {
			case jobs <- job{file: f}:
			case <-ctx.Done():
				return
			}
		}
	}()

	go func() {
		wg.Wait()
		close(out)
	}()

	return out
}

// PRMatch is a PR a session touched and every rule that named it.
type PRMatch struct {
	URL    string   `json:"url"`
	Rules  []string `json:"rules"`
	Issues []string `json:"issues,omitempty"`
}

// MatchPRs answers the PRs a session touched. A PR is named by the tk issues the session claimed or linked
// it to, by a URL in its shell calls, and by an issue linking it whose branch the session pushed.
func MatchPRs(ctx context.Context, st *store.Store, rec *transcript.Record) ([]PRMatch, error) {
	byURL := map[string]*PRMatch{}

	add := func(url, rule, issue string) {
		m := byURL[url]
		if m == nil {
			m = &PRMatch{URL: url}
			byURL[url] = m
		}

		if !slices.Contains(m.Rules, rule) {
			m.Rules = append(m.Rules, rule)
		}

		if issue != "" && !slices.Contains(m.Issues, issue) {
			m.Issues = append(m.Issues, issue)
		}
	}

	claimed, err := st.SessionPRLinks(ctx, rec.SessionID)
	if err != nil {
		return nil, fmt.Errorf("matching session to its issues: %w", err)
	}

	for _, l := range claimed {
		add(l.URL, RuleTKLink, l.IssueID)
	}

	for _, pr := range rec.PRs {
		add(pr.URL, string(pr.Rule), "")
	}

	pushed, err := st.BranchPRLinks(ctx, rec.Branches)
	if err != nil {
		return nil, fmt.Errorf("matching session branches to issues: %w", err)
	}

	for _, l := range pushed {
		add(l.URL, RuleBranch, l.IssueID)
	}

	out := make([]PRMatch, 0, len(byURL))
	for _, m := range byURL {
		out = append(out, *m)
	}

	slices.SortFunc(out, func(a, b PRMatch) int { return strings.Compare(a.URL, b.URL) })

	return out, nil
}
