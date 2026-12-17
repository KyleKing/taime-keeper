package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/kyleking/aragonite/tui/card"
	"github.com/kyleking/aragonite/tui/keyhint"
	"github.com/kyleking/aragonite/tui/skin"
	"github.com/kyleking/aragonite/tui/split"
	"github.com/kyleking/aragonite/tui/theme"

	"github.com/kyleking/taime-keeper/internal/tui/gantt"
)

// Appearance is what the terminal told us about how to draw.
type Appearance struct {
	Profile colorprofile.Profile
	Dark    bool
}

func accent(p theme.Palette) color.Color { return p.Teal }

func newSkin(a Appearance) skin.Skin {
	p := theme.ForBackground(a.Dark)

	return skin.For(p, accent(p), a.Profile)
}

type styles struct {
	fills fills
	skin  skin.Skin
	hint  keyhint.Styles
	// color is false without color, where chart fills fall back to their glyphs.
	color bool
}

// fills are the background colors a chart's spans paint, one per kind of time.
type fills struct {
	active, critical, over, forecast, forecastCritical, ink color.Color
}

// forecastTint is how much of the critical color a forecast on the critical path takes over the forecast gray.
const forecastTint = 0.35

func newStyles(a Appearance) *styles {
	s := newSkin(a)
	p := theme.ForBackground(a.Dark)

	return &styles{
		skin:  s,
		hint:  keyhint.Styles{Key: s.Key, Text: s.Subtitle, Head: s.Heading, Off: s.Muted},
		color: a.Profile > colorprofile.Ascii,
		fills: fills{
			active: p.Lavender, critical: accent(p), over: p.Peach, forecast: p.Surface2,
			forecastCritical: theme.Blend(p.Surface2, accent(p), forecastTint), ink: p.Base,
		},
	}
}

// ganttCell draws a chart run. On a row with space above and below, a fill is background color behind blank cells;
// in a stack of rows it keeps its glyph, inked in the fill color, so the rows stay apart.
func (st *styles) ganttCell(r gantt.Run, spaced bool) string {
	bg, ok := st.fillColor(r)

	switch {
	case !st.color || !ok:
		return st.ganttFace(r).Render(r.Text)
	case !spaced:
		return lipgloss.NewStyle().Foreground(bg).Render(r.Text)
	}

	text := strings.Repeat(" ", ansi.StringWidth(r.Text))
	if r.Now {
		text = strings.Repeat("┊", ansi.StringWidth(r.Text))
	}

	return lipgloss.NewStyle().Background(bg).Foreground(st.fills.ink).Render(text)
}

// fillColor is the background a fill run paints; waits and estimates stay glyphs.
func (st *styles) fillColor(r gantt.Run) (color.Color, bool) {
	f := st.fills

	switch {
	case r.Class == gantt.ClassActive && r.Over:
		return f.over, true
	case r.Class == gantt.ClassActive && r.Critical:
		return f.critical, true
	case r.Class == gantt.ClassActive:
		return f.active, true
	case r.Class == gantt.ClassForecastActive && r.Critical:
		return f.forecastCritical, true
	case r.Class == gantt.ClassForecastActive:
		return f.forecast, true
	}

	return nil, false
}

func (st *styles) split() split.Styles { return split.Styles{Rule: st.skin.Hairline} }

func (st *styles) card() card.Styles { return card.Styles{Edge: st.skin.Edge} }

// ganttFace maps a chart run to a face. The glyphs carry every distinction, so
// the faces only add emphasis and survive NO_COLOR as weight.
func (st *styles) ganttFace(r gantt.Run) lipgloss.Style {
	s := st.skin
	face := s.Body

	switch r.Class {
	case gantt.ClassActive, gantt.ClassCritical, gantt.ClassPlain, gantt.ClassLabel:
	case gantt.ClassWait:
		face = s.Edge
	case gantt.ClassSummary:
		face = s.Subtitle
	case gantt.ClassAtRisk, gantt.ClassDue:
		face = s.Warning
	case gantt.ClassLate:
		face = s.Error
	case gantt.ClassNow, gantt.ClassSelected:
		face = s.Accent
	case gantt.ClassAxis:
		face = s.Hairline
	case gantt.ClassDone, gantt.ClassEdge, gantt.ClassEstimate, gantt.ClassForecastActive, gantt.ClassForecastWait,
		gantt.ClassUnestimated:
		face = s.Muted
	}

	if r.Over {
		face = s.Warning
	}

	if r.Now {
		face = s.Accent
	}

	if r.Critical {
		face = s.Accent.Bold(true)
	}

	return face
}
