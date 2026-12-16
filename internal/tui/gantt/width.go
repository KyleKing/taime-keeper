package gantt

import "unicode"

const wideCells = 2

// cellWidth answers how many terminal cells r occupies: 0 for marks and
// controls, 2 for East Asian wide and emoji ranges, 1 otherwise.
func cellWidth(r rune) int {
	switch {
	case r < ' ' || r == 0x7f, unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe6f, r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1faff, r >= 0x20000 && r <= 0x3fffd:
		return wideCells
	default:
		return 1
	}
}

// TextWidth answers how many terminal cells s occupies.
func TextWidth(s string) int {
	w := 0
	for _, r := range s {
		w += cellWidth(r)
	}

	return w
}

// fitText cuts s to at most w cells, ending in an ellipsis when it cut, and pads with spaces to exactly w.
func fitText(s string, w int) string {
	if w <= 0 {
		return ""
	}

	if TextWidth(s) > w {
		s = cutText(s, w-1) + "…"
	}

	return s + spaces(w-TextWidth(s))
}

func cutText(s string, w int) string {
	used := 0
	out := make([]rune, 0, len(s))

	for _, r := range s {
		cw := cellWidth(r)
		if used+cw > w {
			break
		}

		used += cw

		out = append(out, r)
	}

	return string(out)
}

func spaces(n int) string {
	if n <= 0 {
		return ""
	}

	b := make([]byte, n)
	for k := range b {
		b[k] = ' '
	}

	return string(b)
}
