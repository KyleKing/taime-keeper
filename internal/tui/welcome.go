package tui

import (
	"github.com/kyleking/aragonite/tui/coach"
	"github.com/kyleking/aragonite/tui/keyhint"
	"github.com/kyleking/aragonite/tui/keys"
)

func newWelcome(km *keys.Keymap) *coach.Welcome {
	w := &coach.Welcome{
		Title: "Welcome to tk",
		Lead: "What your coding agents are working on: the questions and waits that need you, " +
			"and whether each goal lands on time.",
		Starters: []keyhint.Hint{
			{Key: "j/k", What: "select a row"},
			{Key: "⏎", What: "answer a question, or open the detail"},
			{Key: keyEsc, What: "back to the overview"},
			{Key: "tab", What: "next tab"},
			{Key: "ctrl+l", What: "reload and check GitHub"},
		},
	}
	w.HelpKeysFrom(km)

	return w
}
