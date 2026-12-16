package tui_test

import (
	"os"
	"testing"
	"time"

	"github.com/kyleking/aragonite/hermetic"
)

// TestMain runs the tests in a home of their own, draws the plain icon set, and fixes the zone due days are read in.
func TestMain(m *testing.M) {
	for _, v := range []string{
		"ARAGONITE_ICONS", "TERM_PROGRAM", "WEZTERM_PANE", "WEZTERM_EXECUTABLE", "KITTY_WINDOW_ID",
		"GHOSTTY_RESOURCES_DIR", "TK_OFFLINE",
	} {
		if err := os.Unsetenv(v); err != nil {
			panic(err)
		}
	}

	//nolint:gosmopolitan // a golden must not depend on the machine's zone, which due days are read in
	time.Local = time.UTC

	hermetic.Main(m, hermetic.App("taime-keeper"), hermetic.Shared("tk.db*"))
}
