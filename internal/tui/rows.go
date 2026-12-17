package tui

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kyleking/aragonite/tui/glyph"
	"github.com/kyleking/aragonite/tui/palette"
)

// row is one entry of a list: a mark, an optional lead column, a title wrapped to two lines, and a quieter meta
// line when there is one.
type row struct {
	markFace lipgloss.Style
	// chart, when set, draws the row's bar on a line of its own beneath the rest.
	chart *inlineChart
	id    string
	mark  string
	// lead is a fixed column between the mark and the title, such as a time.
	lead  string
	title string
	// aside is quieter text flush right on the title's line, taking at most asideShare percent of the row.
	aside string
	// cols is styled fixed-width text right after the title on its line, never cut.
	cols string
	// bar, when set, draws the rest of the title's line past cols, given its width.
	bar  func(w int) string
	meta string
	// section, when set, is the heading drawn above this row, the first of its section.
	section string
	// note is the section heading's count.
	note  string
	depth int
	// titleRows caps the title's lines, maxTitleRows when zero.
	titleRows int
	// titleCells, when set, fixes the title's width with its indent, so cols and bar line up across rows.
	titleCells int
	recede     bool
}

const (
	asideShare   = 35
	asideGap     = 2
	rowGutter    = 3
	rowIndent    = 2
	rowRightPad  = 1
	maxTitleRows = 2
)

func (r *row) leadWidth() int {
	if r.lead == "" {
		return 0
	}

	return ansi.StringWidth(r.lead) + 1
}

func (r *row) textWidth(w int) int {
	return max(w-rowGutter-r.leadWidth()-rowIndent*r.depth-rowRightPad, 1)
}

// asideWidth is the cells the aside and its gap take from the title's line.
func (r *row) asideWidth(w int) int {
	if r.aside == "" {
		return 0
	}

	return min(ansi.StringWidth(r.aside), r.textWidth(w)*asideShare/percent) + asideGap
}

func (r *row) colsWidth() int {
	if r.cols == "" {
		return 0
	}

	return ansi.StringWidth(r.cols) + asideGap
}

// titleWidth is the cells the title gets on its line.
func (r *row) titleWidth(w int) int {
	rest := r.textWidth(w) - r.asideWidth(w) - r.colsWidth()
	if r.titleCells > 0 {
		rest = min(rest, min(r.titleCells, r.textWidth(w)*timelineShare/percent)-rowIndent*r.depth)
	}

	return max(rest, 1)
}

// barCells is the cells left for the bar past the title and cols.
func (r *row) barCells(w int) int {
	return max(r.textWidth(w)-r.titleWidth(w)-r.colsWidth()-asideGap, 1)
}

func (r *row) maxTitle() int {
	if r.titleRows > 0 {
		return r.titleRows
	}

	return maxTitleRows
}

func (r *row) titleLines(w int) []string {
	tw := r.titleWidth(w)
	lines := palette.Wrap(glyph.Settle(strings.Join(strings.Fields(r.title), " ")), tw)

	if n := r.maxTitle(); len(lines) > n {
		rest := strings.Join(lines[n-1:], " ")
		lines = append(lines[:n-1], ansi.Truncate(rest, tw, "…"))
	}

	return lines
}

func (r *row) height(w int) int {
	h := len(r.titleLines(w))
	if r.meta != "" {
		h++
	}

	if r.section != "" {
		h++
	}

	if r.chart != nil {
		h++
	}

	return h
}

// lines draws the row into exactly height(w) lines of w cells.
func (m *Model) rowLines(r *row, w int, selected bool) []string {
	sk := &m.st.skin
	title := sk.Body
	meta := sk.Subtitle

	if r.recede {
		title, meta = sk.Subtitle, sk.Muted
	}

	indent := strings.Repeat(" ", rowIndent*r.depth)
	cont := strings.Repeat(" ", rowGutter+r.leadWidth()) + indent
	titles := r.titleLines(w)
	out := make([]string, 0, len(titles)+1)

	for k, t := range titles {
		head := cont
		if k == 0 {
			head = " " + r.markFace.Render(r.mark) + " " + indent
			if r.lead != "" {
				head += sk.Subtitle.Render(r.lead) + " "
			}
		}

		line := head + title.Render(t)
		if k == 0 {
			line += r.tail(t, w, meta)
		}

		out = append(out, line)
	}

	if r.meta != "" {
		out = append(out, cont+meta.Render(ansi.Truncate(r.meta, r.textWidth(w), "…")))
	}

	for k := range out {
		if selected {
			out[k] = sk.Select(out[k], w)

			continue
		}

		out[k] = fit(out[k], w)
	}

	if r.chart != nil {
		out = append(out, m.barLine(r.chart.at(barWidth(w)).bars[r.id], w, selected))
	}

	if r.section != "" {
		out = append([]string{fit(sk.Rule(r.section, r.note, w), w)}, out...)
	}

	return out
}

// tail is what follows the title on its first line: cols and the bar, then the aside flush right.
func (r *row) tail(t string, w int, meta lipgloss.Style) string {
	var out string

	if r.cols != "" || r.bar != nil {
		out += strings.Repeat(" ", max(r.titleWidth(w)-ansi.StringWidth(t), 0)+asideGap) + r.cols
	}

	if r.bar != nil {
		out += strings.Repeat(" ", asideGap) + r.bar(r.barCells(w))
	}

	if r.aside != "" {
		aw := r.asideWidth(w) - asideGap
		gap := strings.Repeat(" ", max(r.textWidth(w)-aw-ansi.StringWidth(t), 0))
		out += gap + meta.Render(ansi.Truncate(r.aside, aw, "…"))
	}

	return out
}

// barLine places a row's bar past the mark gutter. Selected, the band fills the cells around the bar and leaves the
// bar's own colors alone.
func (m *Model) barLine(bar string, w int, selected bool) string {
	gutter := strings.Repeat(" ", rowGutter)
	if !selected {
		return fit(gutter+bar, w)
	}

	rest := max(w-rowGutter-ansi.StringWidth(bar), 0)

	return m.st.skin.Select(gutter, rowGutter) + bar + m.st.skin.Select(strings.Repeat(" ", rest), rest)
}

// fit pads or cuts a styled line to exactly w cells.
func fit(s string, w int) string {
	if n := ansi.StringWidth(s); n < w {
		return s + strings.Repeat(" ", max(w-n, 0))
	}

	return ansi.Truncate(s, w, "")
}

// loose answers whether any row can take more than one line, which earns every row a blank line above it.
func loose(rows []row) bool {
	return slices.ContainsFunc(rows, func(r row) bool { return r.meta != "" || r.chart != nil || r.maxTitle() > 1 })
}

// gap is the blank lines above row k when the list is drawn from offset: none for the first row shown, one between
// rows of a loose list, and one above every section heading.
func gap(rows []row, k, offset int, spaced bool) int {
	if k == offset || (!spaced && rows[k].section == "") {
		return 0
	}

	return 1
}

// renderList draws rows from offset into exactly h lines of w cells.
func (m *Model) renderList(rows []row, selected string, offset, w, h int) []string {
	out := make([]string, 0, h)
	spaced := loose(rows)

	for k := offset; k < len(rows) && len(out) < h; k++ {
		for range gap(rows, k, offset, spaced) {
			out = append(out, strings.Repeat(" ", w))
		}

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

	spaced := loose(rows)

	for offset < sel {
		used := 0
		for k := offset; k <= sel; k++ {
			used += gap(rows, k, offset, spaced) + rows[k].height(w)
		}

		if used <= h {
			break
		}

		offset++
	}

	return offset
}
