package tui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kyleking/aragonite/tui/coach"
	"github.com/kyleking/aragonite/tui/keys"
	"github.com/kyleking/aragonite/tui/launch"
	"github.com/kyleking/aragonite/tui/palette"
	"github.com/kyleking/aragonite/tui/vimtext"

	"github.com/kyleking/taime-keeper/internal/store"
)

type tabID int

// Tabs, in strip order.
const (
	tabInbox tabID = iota
	tabGoals
	tabWork
	tabSessions
	tabLog
	tabCount
)

var tabNames = [tabCount]string{"Inbox", "Goals", "Work", "Sessions", "Log"}

type (
	loadedMsg struct {
		err    error
		note   error
		snap   Snapshot
		synced bool
	}
	refreshMsg  struct{}
	answeredMsg struct {
		err  error
		note string
	}
)

// answerState is the answer field open under a question's card.
type answerState struct {
	field  *vimtext.Field
	itemID string
	text   string
	qid    int64
}

// Model is the root of the TUI: one model with a tab strip, not a model per tab.
type Model struct {
	cmds      commands
	welcome   *coach.Welcome
	st        *styles
	km        *keys.Keymap
	match     *keys.Matcher
	pal       *palette.Model
	ledger    *coach.Ledger
	answer    *answerState
	snap      *Snapshot
	tick      Ticker
	loc       *time.Location
	sel       [tabCount]string
	status    string
	view      chartView
	items     []item
	goals     []goalNode
	work      []workItem
	sessions  []sessionNode
	logEvents []store.Event
	// actorEvents are the last day's events by actor, oldest first.
	actorEvents map[string][]store.Event
	logf        logFilter
	early       launch.Keys
	idx         [tabCount]int
	off         [tabCount]int
	width       int
	refresh     time.Duration
	height      int
	tab         tabID
	ap          Appearance
	loadErr     bool
	statusErr   bool
	loading     bool
	open        bool
	// closedOpen is whether the Work tab lists its recently closed issues.
	closedOpen bool
}

// DefaultKeymap is the app's keymap, the one New takes.
func DefaultKeymap() (*keys.Keymap, error) {
	km, err := newKeymap()
	if err != nil {
		return nil, fmt.Errorf("building the keymap: %w", err)
	}

	return km, nil
}

// New builds the model for a terminal drawn as ap, reading and answering through src.
func New(ctx context.Context, src Source, km *keys.Keymap, ap Appearance, opts Options) *Model {
	st := newStyles(newSkin(ap))
	loc := opts.Location

	if loc == nil {
		loc = time.UTC
	}

	m := &Model{
		cmds: newCommands(ctx, src), loc: loc, st: st, km: km, match: keys.NewMatcher(km),
		pal: palette.New(st.skin), ledger: opts.Ledger, tick: opts.Ticker, refresh: opts.Refresh, ap: ap,
		welcome: newWelcome(km), loading: true,
	}

	if m.tick == nil {
		m.tick = tea.Tick
	}

	if m.refresh <= 0 {
		m.refresh = DefaultRefresh
	}

	m.welcome.OpenIfDue(m.ledger)

	return m
}

// Init loads the plan, checking GitHub once, and starts the refresh timer.
func (m *Model) Init() tea.Cmd { return tea.Batch(m.cmds.sync(), m.after()) }

func (m *Model) after() tea.Cmd {
	return m.tick(m.refresh, func(time.Time) tea.Msg { return refreshMsg{} })
}

// Update handles one message.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.handle(msg)
	m.settle()

	return m, cmd
}

// fullMargins resets the scroll margins a frame drawn at the old height leaves behind, then repaints.
func fullMargins() tea.Cmd {
	return tea.Sequence(
		tea.Raw(ansi.SaveCursor+ansi.SetTopBottomMargins(0, 0)+ansi.RestoreCursor),
		tea.ClearScreen,
	)
}

func (m *Model) handle(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

		return fullMargins()
	case tea.ColorProfileMsg:
		m.ap.Profile = msg.Profile
		m.st = newStyles(newSkin(m.ap))
		m.pal.SetSkin(m.st.skin)
	case tea.KeyPressMsg:
		return m.key(msg)
	case loadedMsg:
		return m.loaded(msg)
	case refreshMsg:
		return m.refreshCmd()
	case answeredMsg:
		return m.answered(msg)
	case vimtext.SubmitMsg:
		return m.submit(msg)
	case vimtext.CancelMsg:
		m.answer = nil
	case palette.RunMsg:
		return m.run(msg.Action, nil)
	default:
		return m.forward(msg)
	}

	return nil
}

func (m *Model) forward(msg tea.Msg) tea.Cmd {
	switch {
	case m.answer != nil:
		return m.answer.field.Update(msg)
	case m.pal.IsOpen():
		return m.pal.Update(msg)
	}

	return nil
}

func (m *Model) refreshCmd() tea.Cmd {
	if m.loading {
		return m.after()
	}

	m.loading = true

	return tea.Batch(m.cmds.load(), m.after())
}

func (m *Model) loaded(msg loadedMsg) tea.Cmd {
	m.loading = false

	if msg.err != nil {
		m.loadErr = m.snap == nil
		m.say("reload failed: "+msg.err.Error(), true)

		return nil
	}

	first := m.snap == nil
	m.loadErr = false
	m.apply(msg.snap)

	if first {
		m.tab = tabInbox
		if len(m.items) == 0 {
			m.tab = tabGoals
		}
	}

	if msg.note != nil {
		m.say("checking GitHub: "+msg.note.Error(), true)
	}

	m.settle()

	_, cmd := launch.Replay(m, m.early.Release())

	return cmd
}

func (m *Model) say(text string, isErr bool) { m.status, m.statusErr = text, isErr }

func (m *Model) apply(s Snapshot) {
	m.snap = &s
	m.items = buildInbox(s)
	m.goals = buildGoals(s)
	m.work = buildWork(s.Report)
	m.sessions = buildSessions(s)
	m.logEvents, m.actorEvents = buildLog(s)

	for t := range tabCount {
		m.reselect(t)
	}

	if m.answer != nil && m.findItem(m.answer.itemID) == nil {
		m.answer = nil
		m.say("that question was answered elsewhere", true)
	}
}

// rows answers the list the tab shows.
func (m *Model) rows(t tabID) []row {
	if m.snap == nil {
		return nil
	}

	switch t {
	case tabInbox:
		return m.inboxRows()
	case tabGoals:
		return m.goalRows()
	case tabWork:
		return m.workRows()
	case tabSessions:
		return m.sessionRows()
	case tabLog:
		return m.logRows()
	case tabCount:
	}

	return nil
}

// reselect keeps the cursor on its item across a reload, or on the row that took its place.
func (m *Model) reselect(t tabID) {
	if m.sel[t] == "" {
		return
	}

	rows := m.rows(t)

	for k := range rows {
		if rows[k].id == m.sel[t] {
			m.idx[t] = k

			return
		}
	}

	if len(rows) == 0 {
		m.sel[t] = ""

		return
	}

	m.idx[t] = min(m.idx[t], len(rows)-1)
	m.sel[t] = rows[m.idx[t]].id
}

func (m *Model) findItem(id string) *item {
	for k := range m.items {
		if m.items[k].id == id {
			return &m.items[k]
		}
	}

	return nil
}

func (m *Model) selectedItem() *item {
	if m.tab != tabInbox || m.sel[tabInbox] == "" {
		return nil
	}

	return m.findItem(m.sel[tabInbox])
}

func (m *Model) selectedGoal() *goalNode {
	if m.tab != tabGoals || m.sel[tabGoals] == "" {
		return nil
	}

	for k := range m.goals {
		if m.goals[k].goal.Issue.ID == m.sel[tabGoals] {
			return &m.goals[k]
		}
	}

	return nil
}

// inboxChip is the inbox tab's count, and whether a question is among what waits.
func (m *Model) inboxChip() (int, bool) {
	n := counts(m.items)

	return len(m.items), n[kindQuestion] > 0
}
