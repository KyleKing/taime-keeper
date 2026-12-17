package tui

import (
	"slices"

	"github.com/kyleking/aragonite/tui/keyhint"
	"github.com/kyleking/aragonite/tui/keys"
)

// Footer priorities: the lowest hint is shed first when the line runs out of room.
const (
	prioReload = 1
	prioTab    = 3
	prioMove   = 4
	prioChart  = 5
	prioBack   = 6
	prioAnswer = 7
	prioEnter  = 8
)

// tabHints is the one key only the current tab answers.
func (m *Model) tabHints(gate keys.Gate) []keyhint.Hint {
	switch m.tab {
	case tabGoals:
		return []keyhint.Hint{{Key: "L", What: "layout", Priority: prioAnswer}}
	case tabLog:
		return []keyhint.Hint{{Key: "/", What: "filter", Priority: prioAnswer}}
	case tabInbox:
		return []keyhint.Hint{gate.Mark(keyhint.Hint{Key: "r", What: "reply", Priority: prioAnswer}, actionAnswer)}
	case tabWork, tabSessions, tabCount:
	}

	return nil
}

func (m *Model) hints() []keyhint.Hint {
	if m.answer != nil {
		return m.answer.field.Hints()
	}

	if m.logf.typing {
		return []keyhint.Hint{
			{Key: keyEnter, What: "keep", Priority: prioEnter, Pin: true},
			{Key: keyEsc, What: "clear", Priority: prioEnter, Pin: true},
		}
	}

	gate := m.gate()
	h := []keyhint.Hint{{Key: "j/k", What: "select", Priority: prioMove}}

	switch it := m.selectedItem(); {
	case it != nil && it.kind == kindQuestion:
		h = append(h, keyhint.Hint{Key: "⏎", What: "answer", Priority: prioEnter})
	case m.tab == tabWork && m.sel[tabWork] == closedToggleID:
		h = append(h, keyhint.Hint{Key: "⏎", What: "toggle closed", Priority: prioEnter})
	case !m.paneShown():
		h = append(h, keyhint.Hint{Key: "⏎", What: "detail", Priority: prioEnter})
	}

	if m.sel[m.tab] != "" || m.open {
		h = append(h, keyhint.Hint{Key: keyEsc, What: "overview", Priority: prioBack})
	}

	if m.chartShown() {
		h = append(h,
			keyhint.Hint{Key: "+/_", What: "zoom", Priority: prioChart},
			keyhint.Hint{Key: "h/l", What: "scroll", Priority: prioChart},
		)

		if v := m.viewOf(m.chartKey()); v.zoom != 0 || v.shift != 0 {
			h = append(h, keyhint.Hint{Key: "0", What: "fit", Priority: prioChart})
		}
	}

	h = append(h, m.tabHints(gate)...)
	h = append(h,
		keyhint.Hint{Key: "tab", What: "next tab", Priority: prioTab},
		keyhint.Hint{Key: ":", What: "command", Priority: prioMove},
		keyhint.Hint{Key: "ctrl+l", What: "reload", Priority: prioReload},
		keyhint.Hint{Key: "?", What: "keys", Priority: prioEnter, Pin: true},
		keyhint.Hint{Key: "q", What: whatQuit, Priority: prioEnter, Pin: true},
	)

	return pinHelpFirst(h)
}

// pinHelpFirst puts help first, so it stays on the line whatever else is shed.
func pinHelpFirst(h []keyhint.Hint) []keyhint.Hint {
	slices.SortStableFunc(h, func(a, b keyhint.Hint) int { return boolRank(b.Key == "?") - boolRank(a.Key == "?") })

	return h
}

func boolRank(b bool) int {
	if b {
		return 1
	}

	return 0
}
