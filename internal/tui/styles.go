package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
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
	skin skin.Skin
	hint keyhint.Styles
}

func newStyles(s skin.Skin) *styles {
	return &styles{
		skin: s,
		hint: keyhint.Styles{Key: s.Key, Text: s.Subtitle, Head: s.Heading, Off: s.Muted},
	}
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
