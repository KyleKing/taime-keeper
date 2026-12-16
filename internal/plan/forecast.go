package plan

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kyleking/taime-keeper/internal/store"
)

// Sample is a closed issue's estimate next to what it actually took.
type Sample struct {
	EstActive    *int       `json:"est_active_min,omitempty"`
	EstWait      *int       `json:"est_wait_min,omitempty"`
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	Type         store.Type `json:"issue_type"`
	Basis        string     `json:"est_basis,omitempty"`
	Labels       []string   `json:"labels,omitempty"`
	ActualActive int        `json:"actual_active_min"`
	ActualWait   int        `json:"actual_wait_min"`
	Score        float64    `json:"score,omitempty"`
}

// Calibration is how far past estimates were off, as the median ratio of
// actual to estimated minutes. Factors stay 1 until MinSamples estimates
// exist, and are clamped to [0.25, 4] so one outlier cannot dominate.
type Calibration struct {
	ActiveFactor float64 `json:"active_factor"`
	WaitFactor   float64 `json:"wait_factor"`
	ActiveN      int     `json:"active_samples"`
	WaitN        int     `json:"wait_samples"`
}

// Units and weights used by calibration, similarity, and duration formatting.
const (
	minFactor      = 0.25 // calibration factors are clamped to [minFactor, maxFactor]
	maxFactor      = 4
	labelWeight    = 3   // similarity score per shared label
	titleWeight    = 4   // similarity score for identical title words
	scorePrecision = 100 // similarity scores are rounded to 1/scorePrecision
	secPerMin      = 60
	minPerHour     = 60
	hoursPerDay    = 24
	minPerDay      = hoursPerDay * minPerHour
)

// MinSamples is how many scored estimates calibration needs before it
// adjusts forecasts.
const MinSamples = 3

// SampleOf answers an issue's estimate next to its actuals so far.
func SampleOf(i *store.Issue, now time.Time) Sample {
	a, w := i.Elapsed(now)

	return Sample{
		ID: i.ID, Title: i.Title, Type: i.Type, Basis: i.EstBasis, Labels: i.Labels,
		EstActive: i.EstActiveMin, EstWait: i.EstWaitMin, ActualActive: Minutes(a), ActualWait: Minutes(w),
	}
}

// Calibrate scores every closed leaf issue that had an estimate.
func (g *Graph) Calibrate(now time.Time) Calibration {
	var active, wait []float64

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Status != store.StatusClosed || !g.Leaf(i) {
			continue
		}

		s := SampleOf(i, now)
		if s.EstActive != nil && *s.EstActive > 0 && s.ActualActive > 0 {
			active = append(active, float64(s.ActualActive)/float64(*s.EstActive))
		}

		if s.EstWait != nil && *s.EstWait > 0 {
			wait = append(wait, float64(s.ActualWait)/float64(*s.EstWait))
		}
	}

	return Calibration{
		ActiveFactor: factor(active), WaitFactor: factor(wait),
		ActiveN: len(active), WaitN: len(wait),
	}
}

func factor(ratios []float64) float64 {
	if len(ratios) < MinSamples {
		return 1
	}

	return math.Min(maxFactor, math.Max(minFactor, median(ratios)))
}

func median(v []float64) float64 {
	s := slices.Clone(v)
	slices.Sort(s)

	mid := len(s) / 2 //nolint:mnd // halving to find the middle element
	if len(s)%2 == 1 {
		return s[mid]
	}

	return mean(s[mid-1 : mid+1])
}

func mean(v []float64) float64 {
	sum := 0.0
	for _, x := range v {
		sum += x
	}

	return sum / float64(len(v))
}

// Similar ranks closed issues by likeness to target (shared labels, same
// type, overlapping title words) so an agent can estimate relative to them.
func (*Graph) Similar(target *store.Issue, others []store.Issue, n int, now time.Time) []Sample {
	words := titleWords(target.Title)

	var out []Sample

	for k := range others {
		o := &others[k]
		if o.ID == target.ID || o.Status != store.StatusClosed || o.Type == store.TypeMilestone {
			continue
		}

		score := 0.0

		for _, l := range o.Labels {
			if slices.Contains(target.Labels, l) {
				score += labelWeight
			}
		}

		if o.Type == target.Type {
			score++
		}

		score += titleWeight * jaccard(words, titleWords(o.Title))

		s := SampleOf(o, now)
		s.Score = math.Round(score*scorePrecision) / scorePrecision
		out = append(out, s)
	}

	sort.SliceStable(out, func(a, b int) bool { return out[a].Score > out[b].Score })

	if len(out) > n {
		out = out[:n]
	}

	return out
}

var stopWords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "to": true, "of": true,
	"for": true, "in": true, "on": true, "with": true, "add": true, "fix": true, "update": true,
}

func titleWords(t string) map[string]bool {
	out := map[string]bool{}

	for _, w := range strings.FieldsFunc(strings.ToLower(t), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		if len(w) > 1 && !stopWords[w] {
			out[w] = true
		}
	}

	return out
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}

	inter := 0

	for w := range a {
		if b[w] {
			inter++
		}
	}

	return float64(inter) / float64(len(a)+len(b)-inter)
}

// Remaining is the calibrated work left on one issue, in minutes.
type Remaining struct {
	Active  float64 `json:"active_min"`
	Wait    float64 `json:"wait_min"`
	Filled  bool    `json:"filled,omitempty"`  // no estimate; the project median stood in
	Overrun bool    `json:"overrun,omitempty"` // already past its calibrated estimate
}

// Forecast is the projection for everything still open in a project.
type Forecast struct {
	ETA          time.Time            `json:"eta"`
	Remaining    map[string]Remaining `json:"-"`
	finish       map[string]float64
	CriticalPath []string    `json:"critical_path"`
	Calibration  Calibration `json:"calibration"`
	WaitMin      float64     `json:"remaining_wait_min"`
	ActiveMin    float64     `json:"remaining_active_min"`
	CriticalMin  float64     `json:"critical_path_min"`
	ParallelMin  float64     `json:"projected_min"`
	FillMin      float64     `json:"fill_min,omitempty"`
	Open         int         `json:"open_leaves"`
	Unestimated  int         `json:"unestimated"`
	Slots        int         `json:"slots"`
}

// Finish answers the projected minutes from now until id is done.
func (f *Forecast) Finish(id string) float64 { return f.finish[id] }

// Forecast projects the remaining work.
//
// Each open leaf costs its calibrated estimate minus time already spent
// (unestimated leaves cost the median estimate). The critical path is the
// longest chain through blocking and parent-child edges, where waits count
// but run in parallel with other work. With slots agents in parallel the
// projection is max(critical path, total active work / slots): crude, but
// explainable, and it says which bound is binding.
func (g *Graph) Forecast(now time.Time, slots int) *Forecast {
	if slots < 1 {
		slots = 1
	}

	f := &Forecast{
		Calibration: g.Calibrate(now), Slots: slots,
		Remaining: map[string]Remaining{}, finish: map[string]float64{},
	}
	f.FillMin = g.fillMinutes()

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.Status == store.StatusClosed || !g.Leaf(i) {
			continue
		}

		r := g.remaining(i, now, f)
		f.Remaining[i.ID] = r
		f.ActiveMin += r.Active
		f.WaitMin += r.Wait
		f.Open++

		if r.Filled {
			f.Unestimated++
		}
	}

	g.criticalPath(f)

	f.ParallelMin = math.Max(f.CriticalMin, f.ActiveMin/float64(slots))
	f.ETA = now.Add(time.Duration(f.ParallelMin * float64(time.Minute))).Truncate(time.Minute)

	return f
}

func (g *Graph) fillMinutes() float64 {
	var est []float64

	for k := range g.Issues {
		i := &g.Issues[k]
		if i.EstActiveMin != nil && g.Leaf(i) {
			est = append(est, float64(*i.EstActiveMin))
		}
	}

	if len(est) == 0 {
		return 30 //nolint:mnd // a neutral default before any estimate exists
	}

	return median(est)
}

func (*Graph) remaining(i *store.Issue, now time.Time, f *Forecast) Remaining {
	a, w := i.Elapsed(now)
	r := Remaining{}

	estActive := f.FillMin
	if i.EstActiveMin != nil {
		estActive = float64(*i.EstActiveMin)
	} else if i.EstWaitMin == nil {
		r.Filled = true
	}

	r.Active = estActive*f.Calibration.ActiveFactor - float64(a)/secPerMin
	if r.Active < 0 {
		r.Active, r.Overrun = 0, i.Status == store.StatusInProgress
	}

	if i.EstWaitMin != nil {
		r.Wait = math.Max(0, float64(*i.EstWaitMin)*f.Calibration.WaitFactor-float64(w)/secPerMin)
	}

	return r
}

// criticalPath computes, for every unfinished issue, the minutes until it is
// done, and records the longest chain.
func (g *Graph) criticalPath(f *Forecast) {
	prev := map[string]string{}
	visiting := map[string]bool{}

	var finish func(id string) float64

	finish = func(id string) float64 {
		if v, ok := f.finish[id]; ok {
			return v
		}

		i := g.byID[id]
		if i == nil || i.Status == store.StatusClosed || visiting[id] {
			return 0
		}

		visiting[id] = true
		defer delete(visiting, id)

		start, from := 0.0, ""

		for _, p := range g.predecessors(id) {
			if v := finish(p); v > start {
				start, from = v, p
			}
		}

		r := f.Remaining[id]
		f.finish[id] = start + r.Active + r.Wait
		prev[id] = from

		return f.finish[id]
	}

	end := ""

	for k := range g.Issues {
		if v := finish(g.Issues[k].ID); v > f.CriticalMin || end == "" && v > 0 {
			f.CriticalMin, end = v, g.Issues[k].ID
		}
	}

	for cur := end; cur != ""; cur = prev[cur] {
		f.CriticalPath = append([]string{cur}, f.CriticalPath...)
	}
}

// predecessors answers what must finish before id can: its blockers, its
// ancestors' blockers, and its children.
func (g *Graph) predecessors(id string) []string {
	out := slices.Clone(g.children[id])

	seen := map[string]bool{}
	for cur := id; cur != "" && !seen[cur]; cur = g.parent[cur] {
		seen[cur] = true
		out = append(out, g.blockers[cur]...)
	}

	return out
}

// Progress summarizes one milestone (or any parent).
type Progress struct {
	Issue       *store.Issue `json:"issue"`
	Leaves      int          `json:"leaves"`
	Closed      int          `json:"closed"`
	DoneMin     float64      `json:"done_est_min"`
	TotalMin    float64      `json:"total_est_min"`
	ActiveMin   float64      `json:"remaining_active_min"`
	WaitMin     float64      `json:"remaining_wait_min"`
	FinishInMin float64      `json:"finish_in_min"`
}

// Progress rolls up the leaves under id against forecast f.
func (g *Graph) Progress(id string, f *Forecast) Progress {
	p := Progress{Issue: g.byID[id], FinishInMin: f.Finish(id)}

	for _, d := range g.Descendants(id) {
		if !g.Leaf(d) {
			continue
		}

		p.Leaves++

		est := f.FillMin
		if d.EstActiveMin != nil {
			est = float64(*d.EstActiveMin)
		}

		p.TotalMin += est

		if d.Status == store.StatusClosed {
			p.Closed++
			p.DoneMin += est

			continue
		}

		r := f.Remaining[d.ID]
		p.ActiveMin += r.Active
		p.WaitMin += r.Wait
	}

	return p
}

// ErrDuration is returned for an unparseable duration.
var ErrDuration = errors.New("invalid duration")

// ParseMinutes reads "45", "45m", "1h30m", "1.5h", or "2d" (a day is 24h) as
// whole minutes.
func ParseMinutes(v string) (int, error) {
	v = strings.TrimSpace(strings.ToLower(v))
	if v == "" {
		return 0, fmt.Errorf("%w: empty", ErrDuration)
	}

	if n, err := strconv.ParseFloat(v, 64); err == nil {
		return int(math.Round(n)), nil
	}

	days := 0.0

	if idx := strings.Index(v, "d"); idx >= 0 {
		n, err := strconv.ParseFloat(v[:idx], 64)
		if err != nil {
			return 0, fmt.Errorf("%w %q", ErrDuration, v)
		}

		days, v = n, v[idx+1:]
	}

	total := days * minPerDay

	if v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return 0, fmt.Errorf("%w %q", ErrDuration, v)
		}

		total += d.Minutes()
	}

	if total < 0 {
		return 0, fmt.Errorf("%w %q: negative", ErrDuration, v)
	}

	return int(math.Round(total)), nil
}

// FormatMinutes renders minutes as 45m, 2h05m, or 3d04h.
func FormatMinutes(m int) string {
	switch {
	case m < 0:
		return "-" + FormatMinutes(-m)
	case m < minPerHour:
		return fmt.Sprintf("%dm", m)
	case m < minPerDay:
		return fmt.Sprintf("%dh%02dm", m/minPerHour, m%minPerHour)
	default:
		return fmt.Sprintf("%dd%02dh", m/minPerDay, (m%minPerDay)/minPerHour)
	}
}
