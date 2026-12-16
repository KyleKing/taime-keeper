package gantt

import "time"

type tick struct {
	label string
	col   int
}

const (
	day         = 24 * time.Hour
	week        = 7 * day
	epochMonday = 4 // days from 1970-01-01 (a Thursday) to the first Monday
	tickGap     = 2 // blank cells kept between two tick labels
)

var tickSteps = []time.Duration{
	15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour,
	day, 2 * day, week, 2 * week, 4 * week,
}

func tickLabel(t time.Time, step time.Duration) string {
	switch {
	case step >= week:
		return t.Format("Jan 02")
	case step >= day || t.Hour() == 0 && t.Minute() == 0:
		return t.Format("Mon 02")
	default:
		return t.Format("15:04")
	}
}

// ticks picks the smallest step whose labels fit without touching and answers each tick's column.
func ticks(from, to time.Time, barW int) []tick {
	span := to.Sub(from)
	if span <= 0 || barW <= 0 {
		return nil
	}

	var out []tick

	for _, step := range tickSteps {
		out = ticksAt(from, to, barW, step)
		if fits(out, step, barW, span) {
			return out
		}
	}

	return out
}

func fits(ts []tick, step time.Duration, barW int, span time.Duration) bool {
	width := TextWidth(tickLabel(time.Date(2000, 1, 3, 0, 0, 0, 0, time.UTC), step)) + tickGap
	cols := float64(step) / float64(span) * float64(barW)

	return cols >= float64(width) || len(ts) <= 1
}

func ticksAt(from, to time.Time, barW int, step time.Duration) []tick {
	var out []tick

	for t := firstTick(from, step); t.Before(to); t = nextTick(t, step) {
		label := tickLabel(t, step)
		col := int(float64(t.Sub(from)) / float64(to.Sub(from)) * float64(barW))

		if col+TextWidth(label) <= barW {
			out = append(out, tick{label: label, col: col})
		}
	}

	return out
}

func nextTick(t time.Time, step time.Duration) time.Time {
	if step >= day {
		return t.AddDate(0, 0, int(step/day))
	}

	return t.Add(step)
}

func firstTick(from time.Time, step time.Duration) time.Time {
	y, m, d := from.Date()
	t := time.Date(y, m, d, 0, 0, 0, 0, from.Location())

	if step < day {
		for t.Add(step).Before(from) || t.Add(step).Equal(from) {
			t = t.Add(step)
		}

		if t.Before(from) {
			t = t.Add(step)
		}

		return t
	}

	days := int(step / day)

	for {
		if (dayIndex(t)-epochMonday)%days == 0 && !t.Before(from) {
			return t
		}

		t = t.AddDate(0, 0, 1)
	}
}

func dayIndex(t time.Time) int {
	return int(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).Unix() / int64(day/time.Second))
}
