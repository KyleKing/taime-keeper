//nolint:goconst,gosmopolitan,mnd // scenario data is literal text, minutes, and counts
package scenario

import (
	"fmt"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/store"
)

const (
	sessLongA   = "d5a2f8e1-3b74-4c09-a6d3-9e1b7c40f852"
	sessLongB   = "2c9e5b07-8a41-4d3f-b1e6-f7a0d4c82b19"
	sessLongC   = "81f6d3a4-5e29-4b70-9c8d-0a3e7b1f6c25"
	sessLongOld = "e47b0d92-1f6a-4c85-8a3e-6d2c9f5b1a70"
)

var longMilestones = []struct{ key, parent, title string }{
	{"m0", "", "Launch readiness for the first orbital attempt, covering every safety, range, and regulatory " +
		"deliverable the vehicle needs"},
	{"m1", "m0", "Flight software, from the guidance loop to the failover logic and the flight data recorder"},
	{"m2", "m1", "Guidance, navigation, and control experiments for the ascent and coast phases"},
	{"m3", "m2", "Attitude estimation filter redesign and its validation against recorded flight data"},
	{"m4", "m3", "Sensor fusion bias models for the gyroscope, accelerometer, magnetometer, and barometer"},
	{"m5", "m4", "遥测与姿态估计的联合标定：在三种温度下重新测量零偏并更新补偿表"},
	{"m2b", "m1", "ＧＲＯＵＮＤ　ＣＯＮＴＲＯＬ　ＣＯＮＳＯＬＥ　ＲＥＷＲＩＴＥ"},
	{"m4b", "m3", "運用手順書の整備と、打ち上げ前レビューで指摘された項目の反映"},
}

var longTitles = []string{
	"Reconcile downlink frame sequence numbers across the primary and redundant radio links when the ground " +
		"station reconnects mid-pass and buffered frames arrive out of order after a dropped carrier",
	"遥测数据帧解析器：在校验和错误时执行重传与降级处理，并将每个通道的错误计数写入飞行日志",
	"飛行制御ソフトウェアの姿勢推定フィルタを拡張カルマンフィルタから誤差状態カルマンフィルタへ再設計する",
	"Fix typo in the abort log line",
	"비행 컴퓨터 이중화 전환 시간을 측정하고 목표값 50밀리초 이내로 줄이기 위한 하드웨어 타이머 조정",
	"ＦＬＩＧＨＴ　ＳＯＦＴＷＡＲＥ　ＣＨＥＣＫＬＩＳＴ　ＦＯＲ　ＴＨＥ　ＰＲＥ－ＬＡＵＮＣＨ　ＲＥＶＩＥＷ",
	"Pin the toolchain",
	"Investigate why the hardware-in-the-loop simulation drifts by more than half a degree after roughly eleven " +
		"minutes of simulated coast when the thermal model is enabled",
	"地上局コンソールのカウントダウン表示がサマータイム切り替え時に一時間ずれる問題を修正する",
	"Add retries",
}

var priorities = []prio{p2, p1, p2, p3, p2, p4, p1, p2, p0}

const longLabel = "needs-hardware-in-the-loop-validation-before-the-launch-readiness-review"

const longDescription = "The current implementation reads the sensor block once per control cycle and trusts the " +
	"timestamp the driver stamps on it. Under load the driver stamps the block when the " +
	"interrupt fires, not when the sample was taken, which skews the integrator by up to two " +
	"milliseconds.\n\n" +
	"Two options: stamp in the sensor hardware, which needs the rev C boards, or reconstruct " +
	"the sample time from the DMA transfer counters, which works on rev B but adds a division " +
	"to the hot path. Prefer the second until rev C boards arrive, and leave a note where the " +
	"division can be removed.\n\n" +
	"遥测解析器需要同样的修复：时间戳必须来自采样时刻，而不是中断时刻。"

func buildLong(s *seeder) {
	s.slots = 3
	longSessions(s)

	for _, m := range longMilestones {
		due := ""
		if m.key == "m3" {
			due = s.due(14)
		}

		s.create(m.key, 13*day, human, issue{
			typ: store.TypeMilestone, pri: p1, parent: m.parent, due: due,
			title: m.title,
		})
	}

	closed := 0

	for i := range 66 {
		key := fmt.Sprintf("l%02d", i)
		created := 12*day - time.Duration(i)*4*hour
		in := longIssue(i)

		s.create(key, created, human, in)
		longState(s, key, i, created, in.est, &closed)

		if i%17 == 0 {
			s.comment(key, created-30*minute, human, strings.Repeat("The owner is on leave until the review, so "+
				"keep this entry current. ", 3))
		}
	}
}

func longIssue(i int) issue {
	in := issue{
		pri: priorities[i%len(priorities)], est: 30 + i%9*20, parent: longMilestones[i%len(longMilestones)].key,
		title: longTitles[i%len(longTitles)],
	}

	if len(in.title) < 40 {
		in.est = 20
	}

	if i%3 == 0 {
		in.title = fmt.Sprintf("%s (%d)", in.title, i)
	}

	if i%4 == 0 {
		in.labels = []string{"avionics", longLabel}
	}

	if i%13 == 0 {
		in.desc = longDescription
	}

	switch i % 11 {
	case 6:
		in.blockedBy = []string{fmt.Sprintf("l%02d", i-1)}
	case 7:
		in.wait = 20
	case 10:
		in.typ = store.TypeCheckpoint
	}

	return in
}

// longState moves issue i out of open: held by a live session, parked, closed with a
// scripted overrun, or deferred. Every other issue stays ready.
func longState(s *seeder, key string, i int, created time.Duration, est int, closed *int) {
	holders := []string{sessLongA, sessLongB, sessLongC}
	ratios := []float64{0.6, 0.9, 1.2, 1.5, 2.0, 1.1}
	sess := holders[i%len(holders)]
	recent := time.Duration(20+i%7*9) * minute

	switch i % 11 {
	case 4:
		s.ran(key, recent, sess, "", active(0))
	case 5:
		s.ran(key, 2*hour+recent, sess, "", active(40*minute), waiting("review", 0))
		s.link(key, hour+recent, sess, prLink(300+i, "Change "+key))
	case 7:
		spent := time.Duration(float64(est)*ratios[*closed%len(ratios)]) * minute
		s.ran(key, created-hour, sessLongOld, fmt.Sprintf("merged #%d", 200+i),
			active(spent), waiting("review", 25*minute), active(10*minute))

		*closed++
	case 8:
		s.deferUntil(key, created-hour, human, s.in(time.Duration(i%5+1)*day))
	case 9:
		s.ran(key, 2*hour+recent, sess, "", active(30*minute), waiting("ci", 0))
	}
}

func longSessions(s *seeder) {
	s.session(sessionSpec{
		id: sessLongA,
		worktree: "/Users/someone-with-a-rather-long-username/Developer/some-very-long-organization-name/rocket-fli" +
			"ght-software-guidance-navigation-and-control-experiments-2026-q1",
		branch: "feature/guidance-navigation-control-experimental-kalman-filter-rewrite-with-extended-state-vecto" +
			"r-and-bias-estimation",
		started: 2 * day, seen: minute, tools: 38, work: 15,
	})
	s.session(sessionSpec{
		id: sessLongB, worktree: "/home/dev/ロケット/飛行制御-実験-ブランチ", branch: "feature/遥测-解析器-重构",
		started: day, seen: 5 * minute, tools: 21, work: 8,
	})
	s.session(sessionSpec{
		id: sessLongC, worktree: "/home/dev/rocket-ground-control-console-rewrite", branch: "ui/ＧＲＯＵＮＤ-ＣＯＮＳＯＬＥ",
		started: 5 * hour, seen: 13 * minute, tools: 9, work: 2,
	})
	s.session(sessionSpec{
		id: sessLongOld, worktree: "/home/dev/rocket", branch: "main",
		started: 13 * day, seen: 2 * day, ended: 2 * day, tools: 44, work: 19,
	})
}
