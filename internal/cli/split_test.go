package cli_test

import (
	"strings"
	"testing"
	"time"
)

func TestStatus_WeekSplitsGoalsFromMaintenance(t *testing.T) { //nolint:paralleltest // newHarness uses t.Setenv
	h := newHarness(t)
	h.env["TK_GOAL_SHARE"] = "60"
	h.now = time.Date(2026, 11, 29, 22, 0, 0, 0, time.Local) //nolint:gosmopolitan // the week is local

	old := strings.TrimSpace(h.ok("create", "Last week", "-t", "chore", "--active", "5h", "--start", "-q"))
	h.advance(30 * time.Minute)
	h.ok("close", old)

	chore := strings.TrimSpace(h.ok("create", "Bump CVE", "-t", "chore", "--active", "30m", "--start", "-q"))
	h.advance(3 * time.Hour)
	h.ok("close", chore)

	m := strings.TrimSpace(h.ok("create", "R1 Reliability", "-t", "milestone", "-l", "reliability-update", "-q"))
	goal := strings.TrimSpace(h.ok("create", "Synthetics", "--parent", m, "--active", "1h", "--start", "-q"))
	h.ok("create", "Later", "--parent", m, "--active", "4h", "--until", "2026-12-20", "-t", "followup", "-q")
	h.advance(3 * time.Hour)
	h.ok("close", goal)

	stamp := h.now.Local().Format("2006-01-02 15:04 MST") //nolint:gosmopolitan // the header is local

	h.contains(h.ok("status"), "("+stamp+")",
		"This week: 4h30m spent, 67% goals · 1h30m planned, 67% goals (target 60% goals, 40% maintenance)")
}
