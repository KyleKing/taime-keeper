package tui

import "math"

const (
	panStep = 0.25
	zoomMax = 6
	zoomMin = -4
)

// chartView is how far the user has zoomed and scrolled the chart of one goal (key "" is the overview of all goals).
// The zero value is the chart's own window.
type chartView struct {
	key   string
	zoom  int
	shift float64
}

func (m *Model) chartKey() string {
	if g := m.selectedGoal(); g != nil {
		return g.goal.Issue.ID
	}

	return ""
}

func (m *Model) chartShown() bool {
	return m.tab == tabGoals && len(m.goals) > 0 && m.answer == nil && m.paneShown()
}

// viewOf answers the view of the chart for key, or the default when the user last steered another chart.
func (m *Model) viewOf(key string) chartView {
	if m.view.key != key {
		return chartView{}
	}

	return m.view
}

func (m *Model) steer(action string) {
	key := m.chartKey()
	v := m.viewOf(key)
	v.key = key
	step := panStep * math.Ldexp(1, -v.zoom)

	switch action {
	case actionChartZoomIn:
		v.zoom = min(v.zoom+1, zoomMax)
	case actionChartZoomOut:
		v.zoom = max(v.zoom-1, zoomMin)
	case actionChartEarlier:
		v.shift -= step
	case actionChartLater:
		v.shift += step
	case actionChartReset:
		v = chartView{key: key}
	}

	m.view = v
}
