package tui

import (
	"github.com/kyleking/aragonite/tui/keys"
)

// Actions the app adds to aragonite's shared vocabulary.
const (
	actionAnswer       = "answer"
	actionChartEarlier = "chart-earlier"
	actionChartLater   = "chart-later"
	actionChartReset   = "chart-reset"
	actionChartZoomIn  = "chart-zoom-in"
	actionChartZoomOut = "chart-zoom-out"
	actionGoalsLayout  = "goals-layout"
	actionPrevTab      = "prev-tab"
	actionSelect       = "select"
	actionTab          = "tab"
)

const (
	keyEsc   = "esc"
	keyEnter = "enter"
)

// toolBindings is every key the app dispatches on, as aragonite's binding table, so the keymap test can hold
// it against the family's.
func toolBindings() []keys.Binding {
	b := func(group, action, what string, seqs ...string) keys.Binding {
		return keys.Binding{Action: action, Keys: seqs, What: what, Group: group}
	}

	return []keys.Binding{
		b(keys.GroupGeneral, keys.ActionQuit, whatQuit, "q"),
		b(keys.GroupGeneral, keys.ActionCancel, whatQuit, "ctrl+c"),
		b(keys.GroupGeneral, keys.ActionHelp, "keys", "?"),
		b(keys.GroupGeneral, keys.ActionPalette, "command", ":"),
		b(keys.GroupGeneral, keys.ActionBack, "clear the selection and show the overview", keyEsc),
		b(keys.GroupGeneral, keys.ActionReload, "reload the plan and check GitHub", "ctrl+l"),
		b(keys.GroupFind, keys.ActionSearch, "filter the log by words, kind:, or actor:", "/"),
		b(keys.GroupMove, keys.ActionLineUp, "select the row above", "k", "up"),
		b(keys.GroupMove, keys.ActionLineDown, "select the row below", "j", "down"),
		b(keys.GroupMove, keys.ActionTop, "first row", "g g", "home"),
		b(keys.GroupMove, keys.ActionBottom, "last row", "G", "end"),
		b(keys.GroupMove, keys.ActionSwitchPane, "next tab", "tab"),
		b(keys.GroupMove, actionPrevTab, "previous tab", "shift+tab"),
		b(keys.GroupMove, actionTab, "go to a tab", "1", "2", "3", "4", "5"),
		b(keys.GroupView, actionChartZoomIn, "zoom the chart in", "+", "="),
		b(keys.GroupView, actionChartZoomOut, "zoom the chart out", "_"),
		b(keys.GroupView, actionChartEarlier, "scroll the chart earlier", "h", "left"),
		b(keys.GroupView, actionChartLater, "scroll the chart later", "l", "right"),
		b(keys.GroupView, actionChartReset, "fit the chart to the open work", "0"),
		b(keys.GroupView, actionGoalsLayout, "switch the goals list between table and timeline", "L"),
		b(keys.GroupWrite, actionSelect, "open the item, answer a question, or expand the closed issues", keyEnter),
		b(keys.GroupWrite, actionAnswer, "answer the selected question", "r"),
	}
}

func newKeymap() (*keys.Keymap, error) {
	return keys.Merge(nil, toolBindings(), nil) //nolint:wrapcheck // the caller names the keymap
}
