//nolint:goconst,mnd // scenario data repeats literal labels, keys, and minutes
package scenario

import (
	"github.com/kyleking/taime-keeper/internal/store"
)

const (
	sessFirst = "a14e0b73-8c2d-4f61-9e05-7b3c1d8f2a46"
	sessLate  = "e8d27a0c-4b95-4136-a7f2-3c60b19d5e84"
)

func buildColdStart(s *seeder) {
	s.session(sessionSpec{
		id: sessFirst, worktree: "/home/dev/rocket", branch: "main", started: 25 * minute, seen: 2 * minute,
		tools: 14, work: 5,
	})

	const basis = "rough guess, no history yet"

	s.create("first", 50*minute, human, issue{
		typ: store.TypeMilestone, pri: p1, due: s.due(7), title: "First flight",
		desc: "Everything between a bare repository and a rocket that leaves the pad.",
	})
	s.create("bus", 48*minute, human, issue{
		pri: p1, est: 120, parent: "first", basis: basis, title: "Wire the engine controller to the flight bus",
	})
	s.create("fixture", 48*minute, human, issue{
		pri: p2, est: 90, parent: "first", basis: basis, title: "Build the pad abort test fixture",
	})
	s.create("checklist", 48*minute, human, issue{
		typ: store.TypeChore, pri: p3, est: 60, parent: "first", basis: basis, title: "Write launch checklist v1",
	})
	s.create("downlink", 48*minute, human, issue{
		pri: p2, est: 150, wait: 30, parent: "first", basis: basis, blockedBy: []string{"bus"},
		title: "Telemetry downlink at 9600 baud",
	})
	s.create("handshake", 48*minute, human, issue{
		pri: p2, est: 180, parent: "first", basis: basis, blockedBy: []string{"downlink"},
		title: "Range communications handshake",
	})
	s.ran("bus", 15*minute, sessFirst, "", active(0))
}

func buildLate(s *seeder) {
	s.slots = 1
	s.session(sessionSpec{
		id: sessLate, worktree: "/home/dev/rocket", branch: "main", started: 5 * hour, seen: 6 * minute, tools: 33,
		work: 14,
	})
	s.session(sessionSpec{
		id: sessOld, worktree: "/home/dev/rocket", branch: "main", started: 9 * day, seen: 4 * day, ended: 4 * day,
		tools: 9, work: 3,
	})
	s.session(sessionSpec{
		id: sessDocs, worktree: "/home/dev/rocket-docs", branch: "docs/manual", started: 2 * day, seen: 12 * hour,
		ended: 12 * hour, tools: 6, work: 2,
	})

	s.create("beta", 12*day, human, issue{
		typ: store.TypeMilestone, pri: p1, due: s.due(-1), title: "Beta cutoff",
		desc: "The cutoff passed yesterday with the pad timeline and valve firmware still open.",
	})
	s.create("docs", 12*day, human, issue{
		typ: store.TypeMilestone, pri: p2, due: s.due(1), title: "Docs freeze",
	})
	s.create("pilot", 12*day, human, issue{
		typ: store.TypeMilestone, pri: p2, due: s.due(3), title: "Pilot customer onboarding",
	})

	lateHistory(s)

	s.create("timeline", 9*day, human, issue{
		pri: p1, est: 120, parent: "beta", title: "Rewrite the pad timeline",
		desc: "Move the countdown from a flat script to a dependency graph the range can audit.",
	})
	s.ran("timeline", 4*hour+20*minute, sessLate, "", active(0))
	s.create("vibration", 9*day, human, issue{
		pri: p1, est: 180, parent: "beta", due: s.due(-3), title: "Payload bay vibration test plan",
	})
	s.create("valve", 9*day, human, issue{
		pri: p1, est: 90, wait: 30, parent: "beta", labels: []string{"avionics"}, title: "Valve controller " +
			"firmware update",
	})
	s.ran("valve", 7*hour, sessLate, "", active(70*minute), waiting("review", 0))
	s.link("valve", 5*hour+50*minute, sessLate, prLink(231, "Valve controller update"))
	s.create("chatter", 3*day, human, issue{
		typ: store.TypeBug, pri: p0, est: 60, parent: "beta", blockedBy: []string{"timeline"}, title: "Valve chatte" +
			"r at cold start",
	})

	s.create("translate", 10*day, human, issue{
		pri: p2, est: 30, wait: 4320, parent: "docs", basis: "the translation vendor quotes three days",
		title: "Translate the operator manual",
	})
	s.ran("translate", day, sessDocs, "", active(30*minute), waiting("external", 0))
	s.create("quickstart", 10*day, human, issue{pri: p2, est: 240, parent: "docs", title: "Rewrite the quickstart"})
	s.create("reference", 10*day, human, issue{pri: p2, est: 300, parent: "docs", title: "API reference pass"})
}

func lateHistory(s *seeder) {
	s.history([]closedWork{
		{
			key: "h-api", sess: sessOld, reason: "merged #201", created: 11 * day, start: 8 * day,
			issue: issue{pri: p2, est: 90, wait: 20, title: "Versioned telemetry endpoint"},
			segs:  []segment{active(80 * minute), waiting("review", 30*minute), active(40 * minute)},
		},
		{
			key: "h-pad", sess: sessOld, reason: "merged #203", created: 11 * day, start: 7 * day,
			issue: issue{pri: p2, est: 60, title: "Pad camera feed in the console"},
			segs:  []segment{active(110 * minute)},
		},
		{
			key: "h-ci", sess: sessOld, reason: "merged #205", created: 11 * day, start: 6 * day,
			issue: issue{typ: store.TypeChore, pri: p3, est: 30, wait: 10, title: "Run the sim suite in CI"},
			segs:  []segment{active(25 * minute), waiting("ci", 12*minute), active(20 * minute)},
		},
		{
			key: "h-bug", sess: sessOld, reason: "merged #207", created: 6 * day, start: 5 * day,
			issue: issue{typ: store.TypeBug, pri: p1, est: 45, title: "Sequence number wraps at 65535"},
			segs:  []segment{active(95 * minute), waiting("review", 25*minute), active(30 * minute)},
		},
	})
}

const (
	sessInboxA = "b3f40c19-7e86-4a2d-9c51-e0d8a6f27b13"
	sessInboxB = "46d1e9a8-0c37-4b5f-8e92-1a7c3d5b60f4"
	sessInboxC = "f09a7c35-2d18-4e6b-b4a0-85c1e3d9f720"
)

const statusPageQuestion = "We have three candidates for the customer-facing status page. The choice changes the " +
	"incident workflow, so I want a decision before I wire anything.\n\n" +
	"Option A is the hosted vendor page. It takes an afternoon to set up, subscriber emails " +
	"already work, and the uptime history is automatic. It costs $79 a month and we cannot " +
	"style the incident timeline.\n\n" +
	"Option B is a static page generated from our own incident records. We control every " +
	"pixel and it costs nothing to host. We would also own subscriber emails, which is about " +
	"two days of work, and the uptime history would be our problem.\n\n" +
	"Option C is to skip a public page for the pilot and send incident emails by hand. It is " +
	"the least work now, and it does not scale past the first three customers.\n\n" +
	"My recommendation is A for the pilot, then revisit after the first quarter. Whichever " +
	"you pick, I also need to know whether pilot customers may see internal component names " +
	"such as telemetry-ingest, or only the three public ones."

func buildInbox(s *seeder) {
	s.slots = 2
	s.session(sessionSpec{
		id: sessInboxA, worktree: "/home/dev/rocket-pilot", branch: "feat/pilot-onboarding",
		started: 6 * hour, seen: 3 * minute, tools: 27, work: 8,
	})
	s.session(sessionSpec{
		id: sessInboxB, worktree: "/home/dev/rocket-api", branch: "feat/public-api",
		started: 30 * hour, seen: 20 * minute, tools: 19, work: 4,
	})
	s.session(sessionSpec{
		id: sessInboxC, worktree: "/home/dev/rocket", branch: "main",
		started: 6 * day, seen: 3 * day, ended: 3 * day, tools: 11, work: 3,
	})

	s.create("pilot", 8*day, human, issue{
		typ: store.TypeMilestone, pri: p1, due: s.due(5), title: "Pilot onboarding",
	})

	inboxHistory(s)
	inboxIssues(s)
	inboxQuestions(s)
	inboxFollowups(s)
}

func inboxHistory(s *seeder) {
	s.history([]closedWork{
		{
			key: "h-invite", sess: sessInboxC, reason: "merged #88", created: 7 * day, start: 6 * day,
			issue: issue{pri: p2, est: 60, parent: "pilot", title: "Invite flow for pilot operators"},
			segs:  []segment{active(70 * minute)},
		},
		{
			key: "h-email", sess: sessInboxC, reason: "merged #90", created: 7 * day, start: 5 * day,
			issue: issue{pri: p2, est: 45, wait: 10, parent: "pilot", title: "Welcome email template"},
			segs:  []segment{active(30 * minute), waiting("review", 14*minute), active(20 * minute)},
		},
		{
			key: "h-seed", sess: sessInboxC, reason: "merged #91", created: 7 * day, start: 4 * day,
			issue: issue{typ: store.TypeChore, pri: p3, est: 20, parent: "pilot", title: "Seed demo data for the " +
				"pilot tenant"},
			segs: []segment{active(35 * minute)},
		},
		{
			key: "h-limit", sess: sessInboxC, reason: "merged #93", created: 7 * day, start: 3*day + 5*hour,
			issue: issue{typ: store.TypeBug, pri: p1, est: 30, parent: "pilot", title: "Rate limiter counts " +
				"retries twice"},
			segs: []segment{active(25 * minute)},
		},
	})
}

func inboxIssues(s *seeder) {
	goal := func(key, title string, est int) {
		s.create(key, 3*day, human, issue{pri: p1, est: est, parent: "pilot", title: title})
	}

	goal("status", "Choose the customer-facing status page", 90)
	goal("retention", "Decide the telemetry retention window", 60)
	goal("sso", "SSO provider integration", 240)
	goal("sla", "Write the pilot SLA wording", 120)
	goal("rate", "Set rate limits for the public API", 90)
	goal("export", "Pick a data export format", 120)
	goal("audit", "Audit log for operator actions", 150)
	s.create("billing", 2*day, human, issue{
		typ: store.TypeBug, pri: p1, est: 45, parent: "pilot", title: "Billing webhook retries on a 4xx response",
	})
	s.create("rotate-keys", day, human, issue{
		typ: store.TypeChore, pri: p3, est: 25, parent: "pilot", title: "Rotate the sandbox signing keys",
	})
}

func inboxQuestions(s *seeder) {
	s.ran("sla", 2*hour, sessInboxA, "", active(0))
	s.ran("audit", 7*hour, sessInboxA, "", active(30*minute))

	s.ran("status", 2*day+25*minute, sessInboxA, "", active(15*minute))
	s.ran("retention", 30*hour+25*minute, sessInboxB, "", active(15*minute))
	s.ran("sso", 7*hour+40*minute, sessInboxA, "", active(30*minute))
	s.ran("export", 50*minute, sessInboxB, "", active(20*minute))

	s.ask("q-status", 2*day, sessInboxA, "status", statusPageQuestion, true)
	s.ask("q-retention", 30*hour, sessInboxB, "retention",
		"How long do we keep raw telemetry? Thirty days is cheap, one year is what the range wants.", true)
	s.ask("q-sso", 7*hour, sessInboxA, "sso",
		"Okta or Google Workspace first? The pilot customer has both.", true)
	s.ask("q-sso-2", 5*hour, sessInboxA, "sso",
		"Do pilot operators need SCIM provisioning on day one, or is manual invite enough?", false)
	s.ask("q-sla", 3*hour, sessInboxA, "sla",
		"Is 99.5 percent monthly uptime a number we can promise, or should the SLA only commit to response times?",
		false)
	s.ask("q-rate", hour, sessInboxB, "rate",
		"The load test shows 600 requests a minute per key is safe. Do we publish 300 to leave headroom?", false)
	s.ask("q-export", 25*minute, sessInboxB, "export",
		"CSV for the pilot, or Parquet? Their analysts asked for Parquet but the ops team uses spreadsheets.", true)
	s.ask("q-billing", 12*minute, sessInboxB, "billing",
		"Should a 4xx from the customer's webhook stop retries, or retry with backoff for a day?", false)
	s.ask("q-tz", 4*day, sessInboxC, "",
		"Which timezone should the pilot customer's weekly reports use, theirs or UTC?", false)
	s.ask("q-pricing", 5*minute, sessInboxA, "",
		"Does the pilot include the console seats or only API access?", false)

	s.ask("q-audit", 6*hour, sessInboxA, "audit",
		"Should the audit log include read access, or only writes?", true)
	s.answer("q-audit", 20*minute, human, "Writes and logins only. Reads are too noisy for the pilot.")
}

func inboxFollowups(s *seeder) {
	s.create("fu-creds", 4*day, sessInboxC, issue{
		typ: store.TypeFollowup, pri: p2, title: "Rotate the staging credentials after the demo",
	})
	s.deferUntil("fu-creds", 4*day, sessInboxC, s.in(-5*hour))
	s.reopen("fu-creds", 5*hour, sessInboxA, "reached "+s.in(-5*hour).Format("Mon Jan 2 15:04"))

	s.create("fu-load", 3*day, sessInboxB, issue{
		typ: store.TypeFollowup, pri: p2, title: "Re-check the rate limit numbers after the load test merges",
	})
	s.link("fu-load", 3*day, sessInboxB, prLink(97, "Load test harness"))
	s.deferUntil("fu-load", 3*day, sessInboxB, s.in(-90*minute))
	s.reopen("fu-load", 90*minute, sessInboxB, "reached "+s.in(-90*minute).Format("Mon Jan 2 15:04"))

	s.create("fu-docs", 2*day, sessInboxB, issue{
		typ: store.TypeFollowup, pri: p3, title: "Link the SLA page from the onboarding email",
	})
	s.deferUntil("fu-docs", 2*day, sessInboxB, s.in(2*day))
}
