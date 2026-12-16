// Package tuitest drives a Bubble Tea v2 model in process and asserts its frames against golden files.
package tuitest

import (
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/kyleking/aragonite/tui/framecheck"
)

var namedKeys = map[string]rune{
	"backspace": tea.KeyBackspace,
	"down":      tea.KeyDown,
	"end":       tea.KeyEnd,
	"enter":     tea.KeyEnter,
	"esc":       tea.KeyEscape,
	"home":      tea.KeyHome,
	"left":      tea.KeyLeft,
	"right":     tea.KeyRight,
	"space":     tea.KeySpace,
	"tab":       tea.KeyTab,
	"up":        tea.KeyUp,
}

// Key builds a key press from a name such as "enter", "ctrl+l", or a printable rune such as "j".
func Key(name string) tea.KeyPressMsg {
	mod := tea.KeyMod(0)
	if rest, ok := strings.CutPrefix(name, "ctrl+"); ok && rest != "" {
		mod |= tea.ModCtrl
		name = rest
	}

	if code, ok := namedKeys[name]; ok {
		return tea.KeyPressMsg{Code: code, Mod: mod}
	}

	r, _ := utf8.DecodeRuneInString(name)
	text := ""

	if mod == 0 {
		text = name
	}

	return tea.KeyPressMsg{Code: r, Text: text, Mod: mod}
}

// Keys builds a message for each name, in order.
func Keys(names ...string) []tea.Msg {
	msgs := make([]tea.Msg, len(names))
	for k, name := range names {
		msgs[k] = Key(name)
	}

	return msgs
}

// Text builds a key press for each rune of s, as typing it would.
func Text(s string) []tea.Msg {
	msgs := make([]tea.Msg, 0, len(s))

	for _, r := range s {
		msgs = append(msgs, tea.KeyPressMsg{Code: r, Text: string(r)})
	}

	return msgs
}

const maxSteps = 1000

// Settle runs cmd and every command its messages answer until none is left. A blocking command (a timer) hangs it.
func Settle(tb testing.TB, m tea.Model, cmd tea.Cmd) tea.Model {
	tb.Helper()

	queue := []tea.Cmd{cmd}

	for steps := 0; len(queue) > 0; steps++ {
		if steps > maxSteps {
			tb.Fatalf("commands did not settle after %d steps", maxSteps)
		}

		next := queue[0]
		queue = queue[1:]

		if next == nil {
			continue
		}

		switch msg := next().(type) {
		case nil, tea.QuitMsg:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		default:
			var more tea.Cmd

			m, more = m.Update(msg)
			queue = append(queue, more)
		}
	}

	return m
}

// Drive sizes m at width by height, settles its Init commands, then sends each msg and settles what it answers.
func Drive(tb testing.TB, m tea.Model, width, height int, msgs ...tea.Msg) tea.Model {
	tb.Helper()

	m = Settle(tb, m, m.Init())
	m, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: height})

	return Send(tb, m, msgs...)
}

// Send sends each msg to m in order and settles what it answers.
func Send(tb testing.TB, m tea.Model, msgs ...tea.Msg) tea.Model {
	tb.Helper()

	for _, msg := range msgs {
		var cmd tea.Cmd

		m, cmd = m.Update(msg)
		m = Settle(tb, m, cmd)
	}

	return m
}

// Frame is the screen m draws, without styling.
func Frame(m tea.Model) string { return ansi.Strip(m.View().Content) }

// AssertGolden compares frame against testdata/<TestName>.golden, updating it under -update. The frame is
// held to framecheck first, since a golden compares bytes and would keep a misaligned frame forever.
func AssertGolden(tb testing.TB, frame string) {
	tb.Helper()
	framecheck.Require(tb, tb.Name(), frame, framecheck.Rulers())
	golden.RequireEqual(tb, frame)
}
