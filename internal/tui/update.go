package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/kyleking/aragonite/tui/coach"
	"github.com/kyleking/aragonite/tui/keys"
	"github.com/kyleking/aragonite/tui/palette"
	"github.com/kyleking/aragonite/tui/vimtext"

	"github.com/kyleking/taime-keeper/internal/store"
)

// The answer field grows from answerRowsMin rows to answerRowsMax.
const (
	answerRowsMin = 2
	answerRowsMax = 6
)

func (m *Model) key(msg tea.KeyPressMsg) tea.Cmd {
	if m.early.Hold(msg) {
		return nil
	}

	m.say("", false)

	k := msg.String()

	if m.welcome.Showing() && !m.welcomeKey(k) {
		return nil
	}

	switch {
	case m.pal.IsOpen():
		return m.pal.Update(msg)
	case m.answer != nil && k != "ctrl+c":
		return m.answer.field.Update(msg)
	case m.logf.typing:
		m.typeFilter(msg)

		return nil
	}

	if match := m.match.Feed(keys.List, k); match.Action != "" {
		return m.run(match.Action, match.Keys)
	}

	return nil
}

func (m *Model) welcomeKey(k string) bool {
	pass := m.welcome.Key(m.ledger, k, time.Now())

	if m.ledger == nil {
		return pass
	}

	if err := m.ledger.Save(); err != nil {
		m.say("saving the coach's notes: "+err.Error(), true)
	}

	return pass
}

// run does what an action asks, as if its key had been pressed.
func (m *Model) run(action string, pressed []string) tea.Cmd {
	if action == coach.WelcomeAction {
		m.welcome.Open()

		return nil
	}

	if why := m.gate()(action); !why.OK {
		m.say(why.Why, true)

		return nil
	}

	switch action {
	case keys.ActionQuit, keys.ActionCancel:
		return tea.Quit
	case keys.ActionHelp:
		m.pal.Open(palette.Browse, m.entries())
	case keys.ActionPalette:
		m.pal.Open(palette.Run, m.entries())
	case keys.ActionReload:
		m.loading = true
		m.say("reloading", false)

		return m.cmds.sync()
	case keys.ActionSearch:
		m.logf.typing = true
	case actionSelect:
		return m.enter()
	case actionAnswer:
		return m.startAnswer()
	case actionChartEarlier, actionChartLater, actionChartReset, actionChartZoomIn, actionChartZoomOut:
		m.steer(action)
	case actionGoalsLayout:
		m.layout = (m.layout + 1) % (layoutTimeline + 1)
	default:
		m.navigate(action, pressed)
	}

	return nil
}

func (m *Model) navigate(action string, pressed []string) {
	switch action {
	case keys.ActionLineDown:
		m.move(1)
	case keys.ActionLineUp:
		m.move(-1)
	case keys.ActionTop:
		m.jump(false)
	case keys.ActionBottom:
		m.jump(true)
	case keys.ActionBack:
		m.back()
	case keys.ActionSwitchPane:
		m.goTab((m.tab + 1) % tabCount)
	case actionPrevTab:
		m.goTab((m.tab + tabCount - 1) % tabCount)
	case actionTab:
		if len(pressed) > 0 {
			m.goTab(tabID(pressed[0][0] - '1'))
		}
	}
}

func (m *Model) gate() keys.Gate {
	return func(action string) keys.Availability {
		switch action {
		case actionAnswer:
			if it := m.selectedItem(); it == nil || it.kind != kindQuestion {
				return keys.Refuse("select a question first")
			}
		case keys.ActionSearch:
			if m.tab != tabLog {
				return keys.Refuse("only the log filters")
			}
		case actionGoalsLayout:
			if m.tab != tabGoals {
				return keys.Refuse("only the goals list switches layout")
			}
		case actionChartEarlier, actionChartLater, actionChartReset, actionChartZoomIn, actionChartZoomOut:
			if !m.chartShown() {
				return keys.Refuse("open the goals chart first")
			}
		case keys.ActionLineDown, keys.ActionLineUp, keys.ActionTop, keys.ActionBottom:
			if len(m.rows(m.tab)) == 0 {
				return keys.Refuse("nothing to select on this tab")
			}
		}

		return keys.Allow()
	}
}

func (m *Model) entries() []palette.Entry {
	entries := palette.FromKeymap(m.km, keys.List, m.gate(), nil)

	return append(entries, coach.WelcomeEntry())
}

func (m *Model) goTab(t tabID) {
	m.tab, m.open = t, false
}

func (m *Model) move(delta int) {
	rows := m.rows(m.tab)
	if len(rows) == 0 {
		return
	}

	i := m.idx[m.tab]

	switch {
	case m.sel[m.tab] == "" && delta > 0:
		i = 0
	case m.sel[m.tab] == "":
		i = len(rows) - 1
	default:
		i = max(min(i+delta, len(rows)-1), 0)
	}

	m.idx[m.tab], m.sel[m.tab] = i, rows[i].id
}

func (m *Model) jump(last bool) {
	rows := m.rows(m.tab)
	if len(rows) == 0 {
		return
	}

	i := 0
	if last {
		i = len(rows) - 1
	}

	m.idx[m.tab], m.sel[m.tab] = i, rows[i].id
}

// back closes the innermost thing open: the pane, then the selection.
func (m *Model) back() {
	switch {
	case m.open:
		m.open = false
	case m.sel[m.tab] != "":
		m.sel[m.tab] = ""
	case m.tab == tabLog && m.logf.query != "":
		m.logf = logFilter{}
		m.reselect(tabLog)
	default:
		m.say("q quits", false)
	}
}

func (m *Model) enter() tea.Cmd {
	if m.tab == tabWork && m.sel[tabWork] == closedToggleID {
		m.closedOpen = !m.closedOpen

		return nil
	}

	if !m.paneShown() {
		m.open = true

		return nil
	}

	if it := m.selectedItem(); it != nil && it.kind == kindQuestion {
		return m.startAnswer()
	}

	return nil
}

func (m *Model) startAnswer() tea.Cmd {
	it := m.selectedItem()
	if it == nil || it.kind != kindQuestion {
		m.say("select a question first", true)

		return nil
	}

	m.open = true
	m.answer = &answerState{
		itemID: it.id, qid: it.q.ID,
		field: vimtext.New("", vimtext.WithID("answer"), vimtext.WithEditor("tk-answer-*.md"),
			vimtext.WithHeight(answerRowsMin, answerRowsMax), vimtext.WithPlaceholder("your answer"),
			vimtext.WithStyles(vimtext.StylesFor(&m.st.skin))),
	}

	return nil
}

func (m *Model) submit(msg vimtext.SubmitMsg) tea.Cmd {
	a := m.answer
	if a == nil {
		return nil
	}

	a.text = strings.TrimSpace(msg.Text)
	if a.text == "" {
		a.field.Reset("")
		m.say("an empty answer is not sent", true)

		return nil
	}

	return m.cmds.answer(a.qid, a.text, m.answerNote(a))
}

// answerNote says what saving did: which issue came back, and that the agent hears next turn.
func (m *Model) answerNote(a *answerState) string {
	note := fmt.Sprintf("answered #%d", a.qid)

	if it := m.findItem(a.itemID); it != nil && it.issue != nil && m.unparksOn(it) {
		note += " · " + it.issue.ID + " unparked"
	}

	return note + " · the agent gets it next turn"
}

// unparksOn reports whether answering the question frees the issue it parked.
func (m *Model) unparksOn(q *item) bool {
	if q.issue.Status != store.StatusWaiting || q.issue.WaitOn != store.WaitHuman {
		return false
	}

	for k := range m.items {
		if o := &m.items[k]; o.kind == kindQuestion && o.id != q.id && o.q.IssueID == q.issue.ID {
			return false
		}
	}

	return true
}

func (m *Model) answered(msg answeredMsg) tea.Cmd {
	if msg.err != nil {
		if m.answer != nil {
			m.answer.field.Reset(m.answer.text)
		}

		m.say(msg.err.Error(), true)

		return nil
	}

	m.answer = nil
	m.say(msg.note, false)
	m.loading = true

	return m.cmds.load()
}

func (m *Model) paneShown() bool { return m.geometry().place != 0 }
