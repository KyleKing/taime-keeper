// Package scenario builds named, deterministic plans for the fake project
// github.com/acme/rocket, through the real store API, so the TUI can be
// rendered in golden tests, PTY tests, and local runs against realistic data.
//
// Every timestamp in a scenario is relative to the now passed to Seed: a live
// demo looks current, and a fixed now gives a byte-stable database.
package scenario

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/store"
)

// Project identity shared by every scenario, so TK_PROJECT can point at it.
const (
	ProjectKey    = "github.com/acme/rocket"
	ProjectPrefix = "rk"
)

// ErrUnknown is returned for a scenario name that does not exist.
var ErrUnknown = errors.New("unknown scenario")

// Scenario is a named history that Seed writes into a fresh database.
type Scenario struct {
	build   func(*seeder)
	Name    string
	Summary string
}

// All answers every scenario, ordered by name.
func All() []Scenario { return slices.Clone(scenarios) }

// Lookup answers the scenario called name.
func Lookup(name string) (Scenario, bool) {
	i := slices.IndexFunc(scenarios, func(sc Scenario) bool { return sc.Name == name })
	if i < 0 {
		return Scenario{}, false
	}

	return scenarios[i], true
}

var scenarios = []Scenario{
	{Name: "busy", Summary: "the rich default: 3 milestones, ~40 issues, live and idle sessions, every wait kind, " +
		"open questions, calibration history", build: buildBusy},
	{Name: "cold-start", Summary: "one milestone with a due day and five estimated goals, no closed history, one " +
		"session", build: buildColdStart},
	{Name: "empty", Summary: "a registered project with nothing in it", build: func(*seeder) {}},
	{
		Name: "inbox", Summary: "ten open questions (one long), issues waiting on a human, and fired follow-ups",
		build: buildInbox,
	},
	{Name: "late", Summary: "milestones that are late, at risk, and have no work tracked", build: buildLate},
	{Name: "long", Summary: "stress text: 70+ issues, a six-level milestone tree, CJK and fullwidth titles, long " +
		"session names", build: buildLong},
}

// Seed writes scenario name into a new database at path, with its history
// ending at now. Issue ids come from a source seeded by the name, so the same
// name and now give the same database. The caller owns path: Seed adds to
// whatever is already there.
func Seed(ctx context.Context, path, name string, now time.Time) (err error) {
	sc, ok := Lookup(name)
	if !ok {
		names := make([]string, 0, len(scenarios))
		for _, sc := range scenarios {
			names = append(names, sc.Name)
		}

		return fmt.Errorf("%w %q (want one of %s)", ErrUnknown, name, strings.Join(names, ", "))
	}

	s := newSeeder(now.UTC().Truncate(time.Second))

	s.st, err = store.Open(ctx, path,
		store.WithClock(func() time.Time { return s.clock }), store.WithIDs(idSource(name)))
	if err != nil {
		return fmt.Errorf("opening %s: %w", path, err)
	}

	defer func() {
		if cerr := s.st.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	sc.build(s)

	return s.replay(ctx)
}

func idSource(name string) *rand.ChaCha8 { return rand.NewChaCha8(sha256.Sum256([]byte(name))) }
