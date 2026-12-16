package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
)

// commands are the model's I/O, bound to the program's context and the Source.
type commands struct {
	loadMsg   func() tea.Msg
	syncMsg   func() tea.Msg
	answerMsg func(qid int64, text, note string) tea.Msg
}

func newCommands(ctx context.Context, src Source) commands {
	return commands{
		loadMsg: func() tea.Msg {
			snap, err := src.Load(ctx)

			return loadedMsg{snap: snap, err: err}
		},
		syncMsg: func() tea.Msg {
			note := src.Reconcile(ctx)
			snap, err := src.Load(ctx)

			return loadedMsg{snap: snap, err: err, note: note, synced: true}
		},
		answerMsg: func(qid int64, text, note string) tea.Msg {
			if err := src.Answer(ctx, qid, text); err != nil {
				return answeredMsg{err: fmt.Errorf("answering #%d: %w", qid, err)}
			}

			return answeredMsg{note: note}
		},
	}
}

// load reads the plan and sync reads it after reconciling with GitHub.
func (c commands) load() tea.Cmd { return c.loadMsg }

func (c commands) sync() tea.Cmd { return c.syncMsg }

func (c commands) answer(qid int64, text, note string) tea.Cmd {
	return func() tea.Msg { return c.answerMsg(qid, text, note) }
}
