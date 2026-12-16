package tui_test

import (
	"fmt"
	"testing"

	"github.com/kyleking/aragonite/tui/framecheck"
)

// TestEveryStateFitsEverySize holds each screen and overlay to framecheck at the sizes a terminal opens at, which
// the goldens, recorded at two of them, cannot see.
func TestEveryStateFitsEverySize(t *testing.T) {
	t.Parallel()

	states := map[string]struct {
		scenario string
		keys     []string
	}{
		"inbox":         {"busy", nil},
		"question":      {"inbox", []string{"j"}},
		"detail opened": {"inbox", []string{"j", "enter"}},
		"answering":     {"inbox", []string{"j", "r", "x"}},
		"goals":         {"long", []string{"2"}},
		"goal selected": {"long", []string{"2", "j", "j"}},
		"palette":       {"busy", []string{":", "r"}},
		"legend":        {"busy", []string{"?"}},
		"empty":         {"empty", nil},
		"work":          {"long", []string{"3"}},
		"work selected": {"busy", []string{"3", "j", "j"}},
		"work closed":   {"busy", []string{"3", "G", "enter", "k"}},
		"sessions":      {"busy", []string{"4"}},
		"session":       {"busy", []string{"4", "j"}},
		"log":           {"long", []string{"5"}},
		"event":         {"busy", []string{"5", "j"}},
		"log filter":    {"busy", []string{"5", "/", "k", "i", "n", "d", ":", "s", "t"}},
	}

	for name, st := range states {
		for _, s := range []size{small, mid, large, {200, 60}} {
			t.Run(fmt.Sprintf("%s/%s", name, s), func(t *testing.T) {
				t.Parallel()

				frame := open(t, st.scenario).run(t, s.w, s.h, st.keys...)
				framecheck.Require(t, t.Name(), frame, framecheck.MaxWidth(s.w), framecheck.Rulers())
			})
		}
	}
}

// TestChromeIsWidthStable holds every literal in the module to the glyph policy.
func TestChromeIsWidthStable(t *testing.T) {
	t.Parallel()

	framecheck.Source(t, "../..", framecheck.SkipFiles("internal/scenario/long.go"))
}
