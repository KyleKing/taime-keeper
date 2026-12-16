package cli

import (
	"context"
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
