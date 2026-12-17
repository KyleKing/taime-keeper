package main_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	xansi "github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
	"github.com/kyleking/aragonite/hermetic"

	"github.com/kyleking/taime-keeper/internal/scenario"
	"github.com/kyleking/taime-keeper/internal/store"
)

const patience = 10 * time.Second

type size struct{ cols, rows int }

func (sz size) String() string { return fmt.Sprintf("%dx%d", sz.cols, sz.rows) }

func (sz size) winsize() *pty.Winsize {
	return &pty.Winsize{Cols: uint16(sz.cols), Rows: uint16(sz.rows)} //nolint:gosec // G115: a terminal fits a uint16
}

var (
	small = size{80, 24}
	large = size{120, 40}
)

var binary string //nolint:gochecknoglobals // set once by TestMain, before any test runs

func TestMain(m *testing.M) {
	hermetic.Main(builder{m}, hermetic.App("taime-keeper"), hermetic.Shared("tk.db*"))
}

type builder struct{ m *testing.M }

func (b builder) Run() int {
	dir, err := os.MkdirTemp("", "tk-e2e")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}

	binary = filepath.Join(dir, "tk")

	//nolint:gosec // G204: builds this package
	build := exec.CommandContext(context.Background(), "go", "build", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "go build: %v\n%s", err, out)

		return 1
	}

	return b.m.Run()
}

// Scroll margins past the bottom row are clamped, as xterm does: the library panics on the next scroll.
func emulate(sz size) *vt.SafeEmulator {
	term := vt.NewSafeEmulator(sz.cols, sz.rows)

	term.RegisterCsiHandler('r', func(params xansi.Params) bool {
		if height := term.Emulator.Height(); len(params) > 1 && params[1].Param(0) > height {
			params[1] = xansi.Param(height)
		}

		return false
	})

	go io.Copy(io.Discard, term) //nolint:errcheck // it ends with the test binary

	return term
}

// answers is what a terminal replies to the queries Bubble Tea asks, which a bare pty never answers.
var answers = []struct{ query, reply string }{ //nolint:gochecknoglobals // a table of constants
	{"\x1b]11;?", "\x1b]11;rgb:1e1e/1e1e/1e1e\a"},
	{"\x1b[c", "\x1b[?62;22c"},
	{"\x1b[?2026$p", "\x1b[?2026;2$y"},
	{"\x1b[?2027$p", "\x1b[?2027;2$y"},
}

type screen struct {
	t       *testing.T
	pty     *os.File
	cmd     *exec.Cmd
	term    *vt.SafeEmulator
	drained chan struct{}
	mu      sync.Mutex
}

func scenarioEnv(t *testing.T, name string) ([]string, string) {
	t.Helper()

	home := t.TempDir()
	db := filepath.Join(home, "tk.db")

	if err := scenario.Seed(t.Context(), db, name, time.Now()); err != nil {
		t.Fatal(err)
	}

	state := filepath.Join(home, "state")
	if err := os.MkdirAll(filepath.Join(state, "taime-keeper"), 0o700); err != nil {
		t.Fatal(err)
	}

	welcomed := `{"first":"2026-01-01T00:00:00Z","welcomed":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(state, "taime-keeper", "coach.json"), []byte(welcomed), 0o600); err != nil {
		t.Fatal(err)
	}

	return []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + home, "USER=kyle",
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_STATE_HOME=" + state, "TK_OFFLINE=1", "TK_DB=" + db, "TK_PROJECT=" + scenario.ProjectKey,
		"TERM=xterm-256color", "COLORTERM=truecolor",
	}, db
}

// open waits for the first frame, because a key written before raw mode is echoed and line-buffered.
func open(t *testing.T, sz size, name string) (*screen, string) {
	t.Helper()

	env, db := scenarioEnv(t, name)
	cmd := exec.CommandContext(t.Context(), binary) // #nosec G204 -- the binary TestMain built
	cmd.Dir, cmd.Env = t.TempDir(), env

	f, err := pty.StartWithSize(cmd, sz.winsize())
	if err != nil {
		t.Fatalf("starting tk on a pty: %v", err)
	}

	sc := &screen{t: t, pty: f, cmd: cmd, drained: make(chan struct{}), term: emulate(sz)}

	go sc.drain()

	t.Cleanup(func() { _ = f.Close() }) //nolint:errcheck // the process is already gone by then

	sc.awaitFrame("the inbox", showsInbox)

	if !sc.term.IsAltScreen() {
		t.Fatal("tk draws on the main screen, so a later check that it left the alternate screen proves nothing")
	}

	return sc, db
}

func (s *screen) drain() {
	defer close(s.drained)

	var pending string

	chunk := make([]byte, 4096)

	for {
		n, err := s.pty.Read(chunk)
		s.feed(chunk[:n])

		pending = s.answer(pending + string(chunk[:n]))

		if err != nil {
			return
		}
	}
}

func (s *screen) answer(written string) string {
	for _, a := range answers {
		for {
			i := strings.Index(written, a.query)
			if i < 0 {
				break
			}

			_, _ = s.pty.WriteString(a.reply) //nolint:errcheck // the process is gone once this fails

			written = written[:i] + written[i+len(a.query):]
		}
	}

	const longestQuery = 16

	return written[max(0, len(written)-longestQuery):]
}

// feed drops a chunk the emulator cannot take; the repaint a resize triggers draws the whole frame again.
func (s *screen) feed(chunk []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()

	defer func() { _ = recover() }() //nolint:errcheck // see above

	_, _ = s.term.Write(chunk) //nolint:errcheck // the emulator only fails once it is closed
}

func (s *screen) frame() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return strings.Split(s.term.String(), "\n")
}

func (s *screen) awaitFrame(what string, want func(frame []string) bool) {
	s.t.Helper()

	deadline := time.Now().Add(patience)
	for time.Now().Before(deadline) {
		if want(s.frame()) {
			return
		}

		time.Sleep(10 * time.Millisecond)
	}

	s.t.Fatalf("waiting for %s; the terminal showed:\n%s", what, strings.Join(s.frame(), "\n"))
}

func (s *screen) press(keys string) {
	s.t.Helper()

	if _, err := s.pty.WriteString(keys); err != nil {
		s.t.Fatalf("pressing %q: %v", keys, err)
	}
}

// resize replaces the emulator before the pty changes size, so a repaint never lands in the discarded one.
func (s *screen) resize(sz size) {
	s.t.Helper()

	s.mu.Lock()
	old := s.term.Height()
	s.term = emulate(sz)
	_, _ = s.term.WriteString(xansi.SetTopBottomMargins(1, old)) //nolint:errcheck // only fails once closed
	s.mu.Unlock()

	if err := pty.Setsize(s.pty, sz.winsize()); err != nil {
		s.t.Fatalf("resizing the terminal to %s: %v", sz, err)
	}
}

func (s *screen) exit() int {
	s.t.Helper()

	done := make(chan error, 1)

	go func() { done <- s.cmd.Wait() }()

	var err error

	select {
	case err = <-done:
	case <-time.After(patience):
		s.t.Fatalf("tk did not exit; the terminal showed:\n%s", strings.Join(s.frame(), "\n"))
	}

	code := 0

	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			s.t.Fatalf("waiting for tk: %v", err)
		}

		code = exitErr.ExitCode()
	}

	select {
	case <-s.drained:
	case <-time.After(patience):
		s.t.Fatal("tk exited but its output was still being read")
	}

	return code
}

func rowHas(frame []string, y int, want string) bool {
	return y >= 0 && y < len(frame) && strings.Contains(frame[y], want)
}

func count(frame []string, want string) int {
	n := 0

	for _, row := range frame {
		if strings.Contains(row, want) {
			n++
		}
	}

	return n
}

var questionCard = regexp.MustCompile(`question #(\d+)`)

func showsInbox(frame []string) bool {
	return rowHas(frame, 0, "Inbox") && rowHas(frame, len(frame)-1, "? keys")
}

func (s *screen) requireRestored() {
	s.t.Helper()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.term.IsAltScreen() {
		s.t.Error("tk exited with the alternate screen still on")
	}

	if s.term.CursorHidden() {
		s.t.Error("tk exited with the cursor still hidden")
	}

	if left := strings.Split(s.term.String(), "\n"); count(left, "Inbox") > 0 {
		s.t.Errorf("the TUI is still on the main screen after exit:\n%s", strings.Join(left, "\n"))
	}
}

func TestQuit_RestoresTerminal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		keys     string
		survives bool
	}{
		{name: "q", keys: "q"},
		{name: "ctrl+c", keys: "\x03"},
		{name: "esc never quits", keys: "\x1b", survives: true},
	}

	for _, tt := range tests {
		for _, sz := range []size{small, large} {
			t.Run(tt.name+"/"+sz.String(), func(t *testing.T) {
				t.Parallel()

				sc, _ := open(t, sz, "busy")

				if tt.survives {
					sc.press("j")
					sc.awaitFrame("a selection", func(f []string) bool { return rowHas(f, len(f)-1, "esc overview") })
					sc.press(tt.keys)
					sc.awaitFrame("the selection cleared with the inbox still up", func(f []string) bool {
						return showsInbox(f) && !rowHas(f, len(f)-1, "esc overview")
					})
					sc.press("q")
				} else {
					sc.press(tt.keys)
				}

				if code := sc.exit(); code != 0 {
					t.Fatalf("tk exited %d:\n%s", code, strings.Join(sc.frame(), "\n"))
				}

				sc.requireRestored()
			})
		}
	}
}

func TestResize_RedrawsWithoutStaleRows(t *testing.T) {
	t.Parallel()

	tests := []struct{ from, to size }{{small, large}, {large, small}}

	for _, tt := range tests {
		t.Run(tt.from.String()+" to "+tt.to.String(), func(t *testing.T) {
			t.Parallel()

			sc, _ := open(t, tt.from, "busy")

			for _, sz := range []size{tt.to, tt.from} {
				sc.resize(sz)
				sc.awaitFrame("a whole frame at "+sz.String(), func(f []string) bool {
					return len(f) == sz.rows && showsInbox(f) && count(f, "? keys") == 1 && count(f, "tk   Inbox") == 1
				})
			}

			sc.press("q")

			if code := sc.exit(); code != 0 {
				t.Fatalf("tk exited %d:\n%s", code, strings.Join(sc.frame(), "\n"))
			}
		})
	}
}

func (s *screen) answerFirstQuestion(answer string) int64 {
	s.t.Helper()

	s.press("j")
	s.awaitFrame("a selection", func(f []string) bool { return rowHas(f, len(f)-1, "esc overview") })
	s.press("r")

	var id int64

	s.awaitFrame("the answer field", func(f []string) bool {
		m := questionCard.FindStringSubmatch(strings.Join(f, "\n"))
		if m == nil || count(f, "your answer") == 0 {
			return false
		}

		_, err := fmt.Sscan(m[1], &id)

		return err == nil
	})
	s.press(answer)
	s.awaitFrame("the typed answer", func(f []string) bool { return count(f, answer) > 0 })
	s.press("\r")
	s.awaitFrame("the confirmation", func(f []string) bool { return count(f, "answered #") > 0 })

	return id
}

func questionsAnswered(t *testing.T, db, answer string) []int64 {
	t.Helper()

	st, err := store.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}

	defer st.Close() //nolint:errcheck // a read-only check

	qs, err := st.Questions(t.Context(), store.QuestionFilter{Project: scenario.ProjectKey})
	if err != nil {
		t.Fatal(err)
	}

	var ids []int64

	for i := range qs {
		if qs[i].Answer == answer && qs[i].AnsweredAt != nil {
			ids = append(ids, qs[i].ID)
		}
	}

	return ids
}

func TestAnswer_ReachesTheStore(t *testing.T) {
	t.Parallel()

	const answer = "use the vendor study"

	for _, sz := range []size{small, large} {
		t.Run(sz.String(), func(t *testing.T) {
			t.Parallel()

			sc, db := open(t, sz, "inbox")
			id := sc.answerFirstQuestion(answer)

			sc.press("q")

			if code := sc.exit(); code != 0 {
				t.Fatalf("tk exited %d:\n%s", code, strings.Join(sc.frame(), "\n"))
			}

			if got := questionsAnswered(t, db, answer); len(got) != 1 || got[0] != id {
				t.Errorf("questions answered %q = %v, want only the one on screen, #%d", answer, got, id)
			}
		})
	}
}

func TestNonTTY_PrintsUsage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		stdin func(t *testing.T) *os.File
		name  string
	}{
		{name: "stdin closed", stdin: func(*testing.T) *os.File { return nil }},
		{name: "stdin a terminal", stdin: func(t *testing.T) *os.File {
			t.Helper()

			primary, replica, err := pty.Open()
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() {
				_ = primary.Close() //nolint:errcheck // nothing to report at cleanup
				_ = replica.Close() //nolint:errcheck // nothing to report at cleanup
			})

			return replica
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env, _ := scenarioEnv(t, "busy")

			ctx, cancel := context.WithTimeout(t.Context(), patience)
			defer cancel()

			var out bytes.Buffer

			cmd := exec.CommandContext(ctx, binary) // #nosec G204 -- the binary TestMain built
			cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = t.TempDir(), env, &out, &out

			if in := tt.stdin(t); in != nil {
				cmd.Stdin = in
			}

			if err := cmd.Run(); err != nil {
				t.Fatalf("tk with piped stdout: %v\n%s", err, out.String())
			}

			if !strings.Contains(out.String(), "Usage:") {
				t.Errorf("want the usage text, got:\n%s", out.String())
			}

			if strings.Contains(out.String(), "\x1b") {
				t.Errorf("piped output holds an escape sequence:\n%q", out.String())
			}
		})
	}
}
