package cli

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kyleking/aragonite/transcript"

	"github.com/kyleking/taime-keeper/internal/store"
	"github.com/kyleking/taime-keeper/internal/transcripts"
)

const (
	defaultSessionsSince = "7d"
	defaultSessionsLimit = 30
	minutesPerHour       = 60
	requestLineWidth     = 60
	detailRequestWidth   = 200
	detailAnswerWidth    = 100
)

// sessionSummary is one row of tk sessions.
type sessionSummary struct {
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	ID       string    `json:"id"`
	Cwd      string    `json:"cwd,omitempty"`
	Request  string    `json:"request,omitempty"`
	PRs      []string  `json:"prs,omitempty"`
	Duration int       `json:"duration_sec"`
	Calls    int       `json:"tool_calls"`
	Failures int       `json:"failures"`
	Retries  int       `json:"retries"`
}

// sessionDetail is what tk session show answers.
type sessionDetail struct {
	Hook   *store.Session        `json:"hook_session,omitempty"`
	PRs    []transcripts.PRMatch `json:"prs"`
	Path   string                `json:"path"`
	Record transcript.Record     `json:"record"`
}

func (a *app) indexTranscripts(ctx context.Context) error {
	root, err := transcripts.Root(a.env.Getenv)
	if err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	res, err := transcripts.Index(ctx, a.st, root)
	if res.Read > 0 {
		a.warnf("indexed %d of %d transcripts", res.Read, res.Seen)
	}

	return err //nolint:wrapcheck // names each transcript that failed
}

func cmdSessions(ctx context.Context, a *app, args []string) error {
	fs := a.flags("sessions", "[--since 7d] [-n 30] [--json]")
	since := fs.String("since", defaultSessionsSince, "only sessions that ended within this long, e.g. 12h, 7d")
	limit := fs.Int("n", defaultSessionsLimit, "most sessions to list (0 for all)")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	from, err := a.sinceTime(*since)
	if err != nil {
		return fmt.Errorf("%w: --since: %w", ErrUsage, err)
	}

	if err := a.indexTranscripts(ctx); err != nil {
		return err
	}

	found, err := a.st.TranscriptSessions(ctx, from)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if *limit > 0 && len(found) > *limit {
		found = found[:*limit]
	}

	rows := make([]sessionSummary, len(found))
	for k := range found {
		rows[k] = summarize(&found[k].Record)
	}

	if *asJSON {
		return a.json(rows)
	}

	for k := range rows {
		a.printf("%s\n", sessionLine(&rows[k]))
	}

	return nil
}

func summarize(rec *transcript.Record) sessionSummary {
	row := sessionSummary{
		ID: rec.SessionID, Cwd: rec.Cwd, Start: rec.Start, End: rec.End, Duration: int(rec.Duration().Seconds()),
		Calls: rec.TotalToolCalls(), Failures: rec.Failures, Retries: rec.Retries,
	}

	if len(rec.Requests) > 0 {
		row.Request = rec.Requests[0]
	}

	for _, pr := range rec.PRs {
		row.PRs = append(row.PRs, pr.URL)
	}

	return row
}

func sessionLine(r *sessionSummary) string {
	line := fmt.Sprintf("%s  %-8s %s  %3d calls %2d failed %2d retried", localTime(r.Start).Format("01-02 15:04"),
		formatDuration(time.Duration(r.Duration)*time.Second), shortActor(r.ID), r.Calls, r.Failures, r.Retries)

	if len(r.PRs) > 0 {
		line += fmt.Sprintf("  %d PRs", len(r.PRs))
	}

	if r.Cwd != "" {
		line += "  " + filepath.Base(r.Cwd)
	}

	if r.Request != "" {
		line += "  " + clip(r.Request, requestLineWidth)
	}

	return line
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}

	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}

	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%minutesPerHour)
}

func clip(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > n {
		return string(r[:n-1]) + "…"
	}

	return text
}

func cmdSession(ctx context.Context, a *app, args []string) error {
	fs := a.flags("session", "show <id-prefix> [--json]")
	asJSON := fs.Bool("json", false, "JSON output")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if len(pos) != 2 || pos[0] != "show" {
		return fmt.Errorf("%w: tk session show <id-prefix>", ErrUsage)
	}

	if err := a.indexTranscripts(ctx); err != nil {
		return err
	}

	ts, err := a.st.GetTranscriptSession(ctx, pos[1])
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	prs, err := transcripts.MatchPRs(ctx, a.st, &ts.Record)
	if err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	detail := sessionDetail{Path: ts.File.Path, Record: ts.Record, PRs: prs}

	if hook, err := a.st.GetSession(ctx, ts.Record.SessionID); err == nil {
		detail.Hook = &hook
	}

	if *asJSON {
		return a.json(detail)
	}

	a.sessionDetailText(&detail)

	return nil
}

func (a *app) sessionDetailText(d *sessionDetail) {
	rec := &d.Record

	start, end := localTime(rec.Start), localTime(rec.End)
	a.printf("%s\n  cwd:       %s\n  ran:       %s to %s (%s)\n", rec.SessionID, rec.Cwd,
		start.Format("2006-01-02 15:04"), end.Format("15:04"), formatDuration(rec.Duration()))
	a.printf("  tools:     %d calls, %d failed, %d retried\n", rec.TotalToolCalls(), rec.Failures, rec.Retries)

	if names := toolNames(rec.ToolCalls); names != "" {
		a.printf("             %s\n", names)
	}

	for k, req := range rec.Requests {
		a.printf("  request %d: %s\n", k+1, clip(req, detailRequestWidth))
	}

	for _, ans := range rec.Answers {
		a.printf("  answered:  %s -> %s\n", clip(ans.Question, detailAnswerWidth), clip(ans.Answer, detailAnswerWidth))
	}

	for _, pr := range d.PRs {
		a.printf("  PR:        %s (%s)\n", pr.URL, strings.Join(pr.Rules, ", "))
	}

	if len(rec.Branches) > 0 {
		a.printf("  branches:  %s\n", strings.Join(rec.Branches, ", "))
	}

	if len(rec.Commits) > 0 {
		a.printf("  commits:   %s\n", strings.Join(rec.Commits, ", "))
	}
}

func toolNames(calls map[string]int) string {
	names := slices.SortedFunc(maps.Keys(calls), func(a, b string) int {
		return cmp.Or(cmp.Compare(calls[b], calls[a]), strings.Compare(a, b))
	})

	parts := make([]string, len(names))
	for k, name := range names {
		parts[k] = fmt.Sprintf("%s %d", name, calls[name])
	}

	return strings.Join(parts, ", ")
}
