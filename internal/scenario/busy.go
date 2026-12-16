//nolint:goconst,mnd // scenario data repeats literal labels, keys, and minutes
package scenario

import (
	"strconv"

	"github.com/kyleking/taime-keeper/internal/store"
)

const (
	sessGuidance = "7c1e4b52-9a3d-4f0e-b8a1-5d2c6e9f1a30"
	sessIMU      = "0b9f2a6d-4e17-4c83-a5d0-91e7f3c28b64"
	sessNaN      = "5a8e1c97-2f40-4d6b-8b13-c07e9a5d3f12"
	sessDocs     = "c92f7e08-61ab-4b5d-9f3e-2a84d0b71c65"
	sessOld      = "3e6d9b14-7a52-4c0f-8d27-b5f1a0c94e83"
)

func prLink(n int, title string) store.Link {
	return store.Link{Kind: "pr", URL: "https://github.com/acme/rocket/pull/" + strconv.Itoa(n), Title: title}
}

func buildBusy(s *seeder) {
	s.snapshots, s.slots = true, 3

	busySessions(s)
	busyPlan(s)
	busyHistory(s)
	busyInFlight(s)
	busyBacklog(s)
	busyDeferred(s)
	busyQuestions(s)
}

func busySessions(s *seeder) {
	s.session(sessionSpec{
		id: sessOld, worktree: "/home/dev/rocket", branch: "main",
		started: 13 * day, seen: 4 * day, ended: 4 * day, tools: 31, work: 12,
	})
	s.session(sessionSpec{
		id: sessDocs, worktree: "/home/dev/rocket-docs", branch: "docs/prelaunch",
		started: 3*day + 8*hour, seen: 2*hour + 5*minute, ended: 2*hour + 5*minute, tools: 18, work: 6,
	})
	s.session(sessionSpec{
		id: sessGuidance, worktree: "/home/dev/rocket-guidance", branch: "feat/ascent-guidance",
		started: 2*day + 4*hour, seen: minute, tools: 23, work: 9,
	})
	s.session(sessionSpec{
		id: sessIMU, worktree: "/home/dev/rocket-imu", branch: "fix/imu-drift",
		started: day + 6*hour, seen: 4 * minute, tools: 41, work: 17,
	})
	s.session(sessionSpec{
		id: sessNaN, worktree: "/home/dev/rocket-fix-nan", branch: "fix/quat-nan",
		started: 2*hour + 40*minute, seen: 14 * minute, tools: 12, work: 5,
	})
}

func busyPlan(s *seeder) {
	s.create("launch", 20*day, human, issue{
		typ: store.TypeMilestone, pri: p1, due: s.due(9), title: "Launch readiness",
		desc: "Everything the range needs from us before they grant a window.",
	})
	s.create("flight", 20*day, human, issue{
		typ: store.TypeMilestone, pri: p1, due: s.due(1), parent: "launch", title: "Flight software",
		desc: "Guidance, navigation, and failover for the ascent stage.",
	})
	s.create("ground", 20*day, human, issue{
		typ: store.TypeMilestone, pri: p2, due: s.due(16), title: "Ground control",
		desc: "Telemetry ingest and the operator console.",
	})
}

func busyHistory(s *seeder) {
	closed := []closedWork{
		{
			key: "config", sess: sessOld, reason: "merged #188", created: 19 * day, start: 12 * day,
			issue: issue{
				pri: p2, est: 120, wait: 20, parent: "ground", labels: []string{"ground"},
				title: "TOML mission config loader", basis: "similar to the telemetry config loader",
			},
			segs: []segment{active(55 * minute), waiting("review", 22*minute), active(45 * minute)},
		},
		{
			key: "deps", sess: sessOld, reason: "merged #190", created: 12 * day, start: 11 * day,
			issue: issue{
				typ: store.TypeChore, pri: p3, est: 20, wait: 10, title: "Bump nalgebra to 0.33",
				labels: []string{"deps"},
			},
			segs: []segment{active(9 * minute), waiting("ci", 6*minute), active(6 * minute)},
		},
		{
			key: "uart", sess: sessOld, reason: "merged #176", created: 19 * day, start: 10 * day,
			issue: issue{
				pri: p1, est: 180, wait: 30, parent: "flight", labels: []string{"avionics"},
				title: "UART driver for the GNSS module", basis: "first driver on this board, padded",
			},
			segs: []segment{active(150 * minute), waiting("review", 55*minute), active(180 * minute)},
		},
		{
			key: "ci", sess: sessOld, reason: "merged #184", created: 19 * day, start: 8 * day,
			issue: issue{
				typ: store.TypeChore, pri: p3, est: 30, wait: 8, title: "Cache cargo builds in CI",
				labels: []string{"ci"},
			},
			segs: []segment{active(14 * minute), waiting("ci", 9*minute), active(10 * minute)},
		},
		{
			key: "logger", sess: sessOld, reason: "merged #179", created: 19 * day, start: 7 * day,
			issue: issue{
				pri: p2, est: 150, wait: 60, parent: "flight", labels: []string{"avionics"},
				title: "Ring-buffer flight logger", basis: "flash driver is the unknown",
			},
			segs: []segment{active(130 * minute), waiting("external", 95*minute), active(130 * minute)},
		},
		{
			key: "lock", sess: sessOld, reason: "merged #186", created: 6 * day, start: 5 * day,
			issue: issue{
				typ: store.TypeBug, pri: p0, est: 60, parent: "flight", labels: []string{"safety"},
				title: "Deadlock between the logger and the telemetry thread",
			},
			segs: []segment{active(100 * minute), waiting("review", 30*minute), active(90 * minute)},
		},
		{
			key: "cp-crc", sess: sessDocs, reason: "covered by the parser tests", created: 5 * day, start: 3 * day,
			issue: issue{
				typ: store.TypeCheckpoint, pri: p1, est: 40, parent: "parse",
				title: "CRC and length checks in the frame decoder",
			},
			segs: []segment{active(45 * minute)},
		},
		{
			key: "fmt", sess: sessDocs, reason: "merged #192", created: 3 * day, start: 2*day + 22*hour,
			issue: issue{typ: store.TypeChore, pri: p4, est: 15, title: "Format the workspace with the 2024 " +
				"edition rules"},
			segs: []segment{active(12 * minute)},
		},
		{
			key: "gains", sess: sessGuidance, reason: "gain table checked in, merged #194", created: 4 * day,
			start: 2 * day,
			issue: issue{
				typ: store.TypeCheckpoint, pri: p1, est: 60, wait: 20, parent: "guidance", labels: []string{"avionics"},
				title: "Tune the PID gain table for stage one",
			},
			segs: []segment{active(50 * minute), waiting("review", 35*minute), active(35 * minute)},
		},
	}

	s.create("parse", 19*day, human, issue{
		pri: p1, parent: "ground", labels: []string{"ground"}, title: "Telemetry frame parser",
		desc:   "Decode downlink frames into typed channels and surface per-channel error counts.",
		accept: "Parses the recorded flight 3 downlink with zero unhandled frames.",
	})
	s.create("guidance", 19*day, human, issue{
		pri: p1, parent: "flight", labels: []string{"avionics"}, title: "Ascent guidance loop",
		desc:   "Closed-loop pitch and yaw control from liftoff to staging.",
		accept: "Hardware-in-the-loop sim holds attitude within 0.5 degrees at all three launch azimuths.",
	})

	s.history(closed)

	s.create("crc", 10*day, sessOld, issue{
		typ: store.TypeBug, pri: p1, est: 45, parent: "ground", title: "CRC16 mismatch on frames over 255 bytes",
	})
	s.ran("crc", 9*day, sessOld, "", active(35*minute))
	s.ask("crc-q", 9*day-35*minute, sessOld, "crc",
		"Should frames over 255 bytes be rejected at the link layer or split by the sender?", true)
	s.answer("crc-q", 9*day-75*minute, human,
		"Split at the sender. The link layer stays dumb and rejects anything over 255.")
	s.delivered("crc-q", 9*day-76*minute)
	s.ran("crc", 9*day-77*minute, sessOld, "merged #181", active(35*minute))
}

func busyInFlight(s *seeder) {
	s.create("sim", 4*day, human, issue{
		typ: store.TypeCheckpoint, pri: p1, est: 90, parent: "guidance", labels: []string{"avionics"},
		title: "Hardware-in-the-loop sim run at three launch azimuths",
	})
	s.create("limits", 4*day, human, issue{
		typ: store.TypeCheckpoint, pri: p1, est: 75, parent: "guidance", blockedBy: []string{"sim"},
		title: "Add control-surface rate limits",
	})
	s.create("watchdog", 3*day, human, issue{
		pri: p1, est: 60, wait: 10, parent: "flight", labels: []string{"avionics", "safety"},
		title: "Hardware watchdog timer configuration",
	})
	s.ran("watchdog", 75*minute, sessGuidance, "", active(45*minute), waiting("ci", 0))
	s.link("watchdog", 30*minute, sessGuidance, store.Link{
		Kind: "ci", URL: "https://github.com/acme/rocket/actions/runs/9120451", Title: "CI on feat/watchdog",
	})
	s.ran("sim", 28*minute, sessGuidance, "", active(0))

	s.create("imu", 14*day, human, issue{
		pri: p1, est: 180, parent: "flight", labels: []string{"avionics"}, title: "IMU drift compensation",
		desc:  "Estimate gyro bias online so attitude error stays under a degree across a ten minute coast.",
		basis: "padded for the bias estimator tuning",
	})
	s.ran("imu", 3*hour+40*minute, sessIMU, "", active(80*minute), waiting("ci", 20*minute), active(0))
	s.comment("imu", 5*day, human, "Start with a constant-bias model. Temperature compensation can wait for the "+
		"thermal campaign.")

	s.create("abort", 14*day, human, issue{
		pri: p1, est: 120, wait: 30, parent: "flight", labels: []string{"safety"},
		title: "Abort sequencing state machine",
		desc:  "Model the abort modes as an explicit state table with a transition test for every edge.",
	})
	s.ran("abort", 6*hour, sessDocs, "", active(140*minute), waiting("review", 0))
	s.link("abort", 3*hour+40*minute, sessDocs, prLink(212, "Abort state table"))
	s.link("abort", 3*hour+40*minute, sessDocs, prLink(213, "Abort telemetry hooks"))
	s.comment("abort", 3*hour+39*minute, sessDocs,
		"Two PRs because the telemetry hook split out cleanly. Review the state table first.")

	s.create("baro", 6*day, human, issue{
		pri: p2, est: 90, wait: 4320, parent: "flight", labels: []string{"avionics", "needs-hw"},
		title: "Barometer offset calibration", basis: "vendor ships rev C boards Thursday",
	})
	s.ran("baro", 2*day, sessGuidance, "", active(40*minute), waiting("external", 0))
	s.comment("baro", 2*day-40*minute, sessGuidance, "Offsets need the rev C sensor. Rev B reads 8 hPa high and "+
		"drifts with temperature.")

	s.create("nan", 2*hour+20*minute, sessNaN, issue{
		typ: store.TypeBug, pri: p0, est: 45, parent: "flight", labels: []string{"safety"},
		title: "NaN in quaternion normalize at high roll rate",
	})
	s.ran("nan", 2*hour+18*minute, sessNaN, "", active(0))
	s.link("nan", 2*hour+10*minute, sessNaN, store.Link{
		Kind: "doc", URL: "https://github.com/acme/rocket/issues/41", Title: "Field report from flight 3",
	})
	s.comment("nan", hour, sessNaN, "Repro above 240 deg/s roll. Clamping the norm hides it, so I am fixing the "+
		"integrator.")

	s.create("range", 14*day, human, issue{
		pri: p1, est: 90, wait: 60, parent: "launch", due: s.due(3), labels: []string{"safety"},
		title: "Range safety review packet",
		desc:  "Assemble the flight termination analysis and the abort timeline for the range officer.",
	})
	s.ran("range", 3*hour+5*minute, sessDocs, "", active(30*minute))
	s.link("range", 3*hour, sessDocs, store.Link{
		Kind: "doc", URL: "https://docs.acme.example/range-safety-packet", Title: "Packet draft",
	})

	s.create("docs", day, human, issue{
		typ: store.TypeChore, pri: p2, est: 90, parent: "launch", title: "Draft the pre-launch checklist",
	})
	s.ran("docs", 3*hour+40*minute, sessDocs, "", active(30*minute))
	s.handoff("docs", 3*hour+10*minute, sessDocs, store.Handoff{
		State: "Outline is in docs/prelaunch.md. Sections one to three are written.",
		Next:  "Fill in the go/no-go criteria from the range handbook.",
	})

	s.create("fuzz", 5*day, human, issue{
		typ: store.TypeCheckpoint, pri: p1, est: 60, parent: "parse", labels: []string{"ground", "security"},
		title: "Fuzz corpus for the frame parser",
	})
	s.ran("fuzz", 2*hour+30*minute, sessDocs, "", active(0))
	s.handoff("fuzz", 2*hour+8*minute, sessDocs, store.Handoff{
		State:     "Corpus builder is written. The fuzzer found three crashers, all in the length field decode.",
		Next:      "Minimize the crashers and add them as regression tests.",
		Questions: []string{"Should crashers live in testdata or in a private repo?"},
	})
}

func busyBacklog(s *seeder) {
	s.create("errs", 5*day, human, issue{
		typ: store.TypeCheckpoint, pri: p2, est: 45, parent: "parse", labels: []string{"ground"},
		title: "Per-channel error counters",
	})
	s.create("redund", 14*day, human, issue{
		pri: p1, est: 300, parent: "flight", labels: []string{"avionics", "safety"}, blockedBy: []string{
			"abort",
			"imu",
		},
		title: "Redundant flight computer failover",
	})
	s.comment("redund", 5*day, human, "Hold until abort sequencing lands. The failover reuses its state table.")
	s.create("env", 14*day, human, issue{
		pri: p2, est: 480, wait: 240, parent: "launch", blockedBy: []string{"redund"},
		title: "Environmental test campaign", basis: "two days of chamber time, booked",
	})
	s.create("lint", 3*day, human, issue{
		typ: store.TypeChore, pri: p3, est: 25, parent: "flight", labels: []string{"tech-debt"},
		title: "Enable clippy pedantic on the flight crate",
	})
	s.create("map", 14*day, human, issue{
		pri: p2, est: 240, parent: "ground", blockedBy: []string{"parse"}, labels: []string{"ui"},
		title: "Live trajectory map widget",
	})
	s.create("alerts", 14*day, human, issue{
		pri: p2, est: 150, parent: "ground", blockedBy: []string{"map"}, labels: []string{"ui"},
		title: "Alert thresholds panel",
	})
	s.create("auth", 14*day, human, issue{
		pri: p2, est: 200, parent: "ground", labels: []string{"security"}, title: "Operator login and roles",
	})
	s.create("tz", 2*day, human, issue{
		typ: store.TypeBug, pri: p1, est: 40, parent: "ground", due: s.due(6), labels: []string{"ui"},
		title: "Countdown clock is off by one hour across the DST change",
	})
}

func busyDeferred(s *seeder) {
	s.create("fairing", 5*day, human, issue{
		pri: p2, est: 120, parent: "launch", title: "Fairing separation timing margins",
		desc: "Revisit once the wind tunnel results are in.",
	})
	s.deferUntil("fairing", 4*day, human, s.in(2*day))

	s.create("telem2", 4*day, human, issue{
		pri: p3, est: 180, parent: "ground", title: "Telemetry v2 framing with a version byte",
	})
	s.deferOnIssue("telem2", 3*day, human, "parse")

	s.create("rotate", 3*day, sessDocs, issue{
		typ: store.TypeFollowup, pri: p2, title: "Rotate the ground station API token before the demo",
	})
	s.discoveredFrom("rotate", "auth", 3*day, sessDocs)
	s.deferUntil("rotate", 3*day, sessDocs, s.in(-3*hour))
	s.reopen("rotate", 3*hour, sessGuidance, "reached "+s.in(-3*hour).Format("Mon Jan 2 15:04"))

	s.create("baro-fu", 2*day, sessGuidance, issue{
		typ: store.TypeFollowup, pri: p3, title: "Revisit the barometer filter window once rev C boards arrive",
	})
	s.discoveredFrom("baro-fu", "baro", 2*day, sessGuidance)
	s.deferUntil("baro-fu", 2*day, sessGuidance, s.in(5*day))
}

func busyQuestions(s *seeder) {
	s.ask("range-q", 2*hour+35*minute, sessDocs, "range",
		"The packet needs a flight termination analysis. Do we reuse the vendor's FTS study, or does the range "+
			"want our own?", true)
	s.ask("imu-q", hour+10*minute, sessIMU, "imu",
		"Do we standardize on NED or ENU for the body-frame axes? The drift fix differs by a sign flip on two axes.",
		false)
	s.ask("window-q", 40*minute, sessNaN, "",
		"Is the launch window fixed to the range slot on the 14th, or can we slip a week? It changes whether the "+
			"failover work can wait.", false)
}
