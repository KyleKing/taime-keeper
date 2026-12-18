package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

func cmdAsk(ctx context.Context, a *app, args []string) error {
	fs := a.flags("ask", `[<id>] "question" [--park]`)
	park := fs.Bool("park", false, "move the issue to waiting on human until answered")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if err := need(pos, `tk ask [<id>] "question"`); err != nil {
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
	fs := a.flags("answer", `<number> "answer" | <number> --remove ["reason"]`)
	remove := fs.Bool("remove", false, "withdraw a moot question or one asked by mistake, with no answer")

	pos, err := parse(fs, args)
	if err != nil {
		return err
	}

	if len(pos) == 0 || (len(pos) == 1 && !*remove) {
		return fmt.Errorf("%w: tk answer <number> \"answer\" | tk answer <number> --remove", ErrUsage)
	}

	id, err := strconv.ParseInt(strings.TrimPrefix(pos[0], "#"), 10, 64)
	if err != nil {
		return fmt.Errorf("%w: %q is not a question number (tk status lists them)", ErrUsage, pos[0])
	}

	q, err := a.st.GetQuestion(ctx, id)
	if err != nil {
		return err //nolint:wrapcheck // store errors carry context
	}

	if q.AnsweredAt != nil || q.WithdrawnAt != nil {
		return fmt.Errorf("%w: question #%d is already closed", ErrUsage, id)
	}

	text := strings.TrimSpace(strings.Join(pos[1:], " "))

	if *remove {
		if _, err := a.st.Withdraw(ctx, a.actor, id, text); err != nil {
			return err //nolint:wrapcheck // store errors carry context
		}

		a.printf("removed question #%d\n", id)

		return nil
	}

	if text == "" {
		return fmt.Errorf("%w: an empty answer is not sent", ErrUsage)
	}

	if err := (Source{a: a}).Answer(ctx, id, text); err != nil {
		return err
	}

	a.printf("answered question #%d\n", id)

	return nil
}
