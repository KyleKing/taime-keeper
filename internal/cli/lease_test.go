package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLease_QuietSessionsReturnTheirClaims(t *testing.T) {
	for _, tc := range []struct {
		lease    string
		released bool
	}{
		{"", true},
		{"1h", false},
	} {
		t.Run("lease="+tc.lease, func(t *testing.T) {
			h := newHarness(t)
			h.env["TK_LEASE"] = tc.lease

			merged := filepath.Join(t.TempDir(), "gh.json")
			if err := os.WriteFile(merged,
				[]byte(`{"data":{"p0":{"issueOrPullRequest":{"state":"MERGED"}}}}`), 0o600); err != nil {
				t.Fatal(err)
			}

			t.Setenv("GH_STUB_RESPONSE", merged)

			laneDir := h.dir
			h.env["TK_ACTOR"] = "lane-a"
			h.stdin = `{"session_id":"lane-a","source":"startup"}`
			h.ok("hook", "session-start")

			parser := strings.TrimSpace(h.ok("create", "Parser", "--start", "-q"))
			h.ok("update", parser, "--comment", "parser done, tz test red")
			shipped := strings.TrimSpace(h.ok("create", "Ship it", "--start", "-q"))
			h.ok("update", shipped, "--link", "https://github.com/o/r/pull/7")

			noted := strings.TrimSpace(h.ok("create", "Noted only", "--start", "-q"))
			h.ok("update", noted, "--comment", "up for review at https://github.com/o/r/pull/7")

			manual := t.TempDir()
			h.dir = manual
			kept := strings.TrimSpace(h.ok("create", "By hand", "--start", "-q"))
			h.ok("checkouts", "--reserve", manual, "--for", "kyle")

			h.advance(20 * time.Minute)
			h.stdin = `{"session_id":"lane-a","tool_name":"Read","cwd":"` + laneDir + `"}`
			h.ok("hook", "post-tool")
			h.advance(20 * time.Minute)

			h.env["TK_ACTOR"] = "lane-b"
			h.excludes(h.ok("next"), parser)
			h.advance(11 * time.Minute)

			out := h.ok("next")
			if !tc.released {
				h.excludes(out, parser)
				h.contains(h.ok("show", parser), "in_progress")

				return
			}

			h.contains(out, "Handed off, ready for any lane", parser, "claim lapsed (no activity for 31m)",
				"lane-a worked it 51m", "parser done, tz test red")
			h.excludes(out, kept, shipped, noted)
			h.contains(h.ok("show", kept), "in_progress")
			h.contains(h.ok("show", shipped), "closed", "linked PRs merged: o/r#7")
			h.contains(h.ok("show", noted), "closed", "linked PRs merged: o/r#7")
		})
	}
}

func TestLease_SubagentClaimLapses(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	coordinator, lane := t.TempDir(), t.TempDir()
	hook := func(dir, event string) {
		h.dir = dir
		h.stdin = `{"session_id":"coord","cwd":"` + dir + `"}`
		h.ok("hook", event)
	}

	h.env["TK_ACTOR"] = "coord"
	hook(coordinator, "session-start")
	hook(lane, "post-tool")

	h.dir = coordinator
	own := strings.TrimSpace(h.ok("create", "Coordinate", "--start", "-q"))
	h.dir = lane
	worker := strings.TrimSpace(h.ok("create", "Lane work", "--start", "-q"))
	h.ok("update", worker, "--comment", "halfway through")

	h.advance(20 * time.Minute)
	hook(coordinator, "post-tool")
	h.advance(20 * time.Minute)
	hook(coordinator, "post-tool")

	h.dir = coordinator
	h.ok("status")
	h.contains(h.ok("show", worker), "open", "no activity in")
	h.contains(h.ok("show", own), "in_progress")
}
