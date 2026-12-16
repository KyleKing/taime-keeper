package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kyleking/aragonite/tui/glyph"
	"github.com/kyleking/aragonite/tui/palette"
)

// row is one entry of a list: a mark, a title wrapped to two lines, and a dim meta line.
type row struct {
	markFace lipgloss.Style
	id       string
	mark     string
	title    string
	meta     string
	// section, when set, is the heading drawn above this row, the first of its section.
	section string
	// note is the section heading's count.
	note   string
	depth  int
	recede bool
}

const (
	rowGutter    = 3
	rowIndent    = 2
	rowRightPad  = 1
	maxTitleRows = 2
)

func (r *row) textWidth(w int) int { return max(w-rowGutter-rowIndent*r.depth-rowRightPad, 1) }

func (r *row) titleLines(w int) []string {
	tw := r.textWidth(w)
	lines := palette.Wrap(glyph.Settle(strings.Join(strings.Fields(r.title), " ")), tw)

	if len(lines) > maxTitleRows {
		rest := strings.Join(lines[maxTitleRows-1:], " ")
		lines = append(lines[:maxTitleRows-1], ansi.Truncate(rest, tw, "…"))
	}

	return lines
}

func (r *row) height(w int) int {
	h := len(r.titleLines(w)) + 1
	if r.section != "" {
		h++
	}

	return h
}

// lines draws the row into exactly height(w) lines of w cells.
func (m *Model) rowLines(r *row, w int, selected bool) []string {
	sk := &m.st.skin
	title := sk.Body
	meta := sk.Muted

	if r.recede {
		title = sk.Muted
	}

	indent := strings.Repeat(" ", rowIndent*r.depth)
	cont := strings.Repeat(" ", rowGutter) + indent
	titles := r.titleLines(w)
	out := make([]string, 0, len(titles)+1)

	for k, t := range titles {
		head := cont
		if k == 0 {
			head = " " + r.markFace.Render(r.mark) + " " + indent
		}

		out = append(out, head+title.Render(t))
	}

	out = append(out, cont+meta.Render(ansi.Truncate(r.meta, r.textWidth(w), "…")))

	for k := range out {
		if selected {
			out[k] = sk.Select(out[k], w)

			continue
		}

		out[k] = fit(out[k], w)
	}

	if r.section != "" {
		out = append([]string{fit(sk.Rule(r.section, r.note, w), w)}, out...)
	}

	return out
}

// fit pads or cuts a styled line to exactly w cells.
func fit(s string, w int) string {
	if n := ansi.StringWidth(s); n < w {
		return s + strings.Repeat(" ", max(w-n, 0))
	}

	return ansi.Truncate(s, w, "")
}

// renderList draws rows from offset into exactly h lines of w cells.
func (m *Model) renderList(rows []row, selected string, offset, w, h int) []string {
	out := make([]string, 0, h)

	for k := offset; k < len(rows) && len(out) < h; k++ {
		out = append(out, m.rowLines(&rows[k], w, rows[k].id == selected)...)
	}

	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}

	return out[:h]
}

// reveal answers the offset that keeps row sel fully inside h lines, moving offset as little as it can.
func reveal(rows []row, sel, offset, w, h int) int {
	offset = max(min(offset, len(rows)-1), 0)
	if sel < 0 || sel >= len(rows) {
		return offset
	}

	if sel < offset {
		return sel
	}

	for offset < sel {
		used := 0
		for k := offset; k <= sel; k++ {
			used += rows[k].height(w)
		}

		if used <= h {
			break
		}

		offset++
	}

	return offset
}
