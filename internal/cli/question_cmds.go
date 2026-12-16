package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/kyleking/taime-keeper/internal/plan"
	"github.com/kyleking/taime-keeper/internal/store"
)

func cmdAsk(ctx context.Context, a *app, args []string) error {
	fs := a.flags("ask", `[<id>] "question" [--park]`)
	park := fs.Bool("park", false, "move the issue to waiting on human until answered")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, 1, `tk ask [<id>] "question"`); err != nil {
		return err
	}

	issueID := ""

	if len(pos) > 1 {
		if id, err := a.resolve(ctx, pos[0]); err == nil {
			issueID, pos = id, pos[1:]
		}
	}

	q, err := a.st.Ask(ctx, a.actor, a.proj.Key, issueID, strings.Join(pos, " "), *park)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	a.printf("queued question #%d; the answer arrives in a later turn. Keep working on something else.\n", q.ID)

	if *park {
		a.suggestNext(ctx, "meanwhile")
	}

	return nil
}

func cmdAnswer(ctx context.Context, a *app, args []string) error {
	fs := a.flags("answer", `<question#> "answer"`)

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, answerArgs, `tk answer <question#> "answer"`); err != nil {
		return err
	}

	id, err := strconv.ParseInt(strings.TrimPrefix(pos[0], "#"), 10, 64)
	if err != nil {
		return fmt.Errorf("%w: question number %q", ErrUsage, pos[0])
	}

	q, err := a.st.Answer(ctx, a.actor, id, strings.Join(pos[1:], " "))
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	a.printf("answered #%d; delivered to an agent on its next prompt or tool call\n", q.ID)

	return nil
}

func cmdQuestions(ctx context.Context, a *app, args []string) error {
	fs := a.flags("questions", "[--all] [--json]")
	all := fs.Bool("all", false, "include answered questions")
	asJSON := fs.Bool("json", false, "JSON output")

	if _, err := parse(fs, args); err != nil {
		return err
	}

	qs, err := a.st.Questions(ctx, store.QuestionFilter{Project: a.proj.Key, Open: !*all})
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if *asJSON {
		return a.json(nonNil(qs))
	}

	if len(qs) == 0 {
		a.printf("no open questions\n")
	}

	for k := range qs {
		q := &qs[k]
		a.printf("#%d %s [%s, %s ago] %s\n", q.ID, q.IssueID, shortActor(q.AskedBy), plan.Ago(a.now(), q.AskedAt),
			q.Question)

		if q.AnsweredAt != nil {
			a.printf("    -> %s (%s)\n", q.Answer, shortActor(q.AnsweredBy))
		}
	}

	return nil
}
