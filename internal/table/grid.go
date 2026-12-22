package table

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

// Style is a semantic text style; front ends decide what it looks like.
type Style int

// Styles.
const (
	Plain Style = iota
	Dim
	Bold
	Good
	Warn
	Bad
	// Hue is the first of NumHues colours that tell items apart: Hue,
	// Hue+1 and so on.
	Hue
)

// NumHues is the number of styles from Hue on.
const NumHues = 8

// Span is a run of text in one style.
type Span struct {
	Text  string
	Style Style
}

// Cell is the content of one table cell.
type Cell []Span

// Text returns a cell holding s in the plain style.
func Text(s string) Cell { return Cell{{Text: s}} }

// Styled returns a cell holding s in style st.
func Styled(s string, st Style) Cell { return Cell{{Text: s, Style: st}} }

func (c Cell) plain() string {
	if len(c) == 1 {
		return c[0].Text
	}
	var b strings.Builder
	for _, s := range c {
		b.WriteString(s.Text)
	}
	return b.String()
}

// Col describes one table column.
type Col struct {
	Title string
	// Width is the column's width in terminal cells; for a Flex column it
	// is the minimum, and the column takes all space left over. A width of
	// zero hides the column.
	Width int
	Right bool // right-align
	Flex  bool
	// Prio says how readily the column is dropped when the terminal is
	// too narrow: the highest value goes first, zero only as a last resort.
	Prio int
}

// Fit returns cols laid out for a terminal width cells wide: columns that do
// not fit are hidden, highest Prio first, and the flex column takes the
// remaining space.
func Fit(cols []Col, width int) []Col {
	out := slices.Clone(cols)
	total := func() int {
		n, sum := 0, 0
		for _, c := range out {
			if c.Width > 0 {
				n++
				sum += c.Width
			}
		}
		return sum + max(n-1, 0)
	}
	for total() > width {
		drop := -1
		for i, c := range out {
			if c.Width == 0 || c.Flex {
				continue
			}
			// >= so that among equals the rightmost goes first.
			if drop < 0 || c.Prio >= out[drop].Prio {
				drop = i
			}
		}
		if drop < 0 {
			break
		}
		out[drop].Width = 0
	}
	for i := range out {
		if out[i].Flex && out[i].Width > 0 {
			out[i].Width = max(out[i].Width+width-total(), 1)
			break
		}
	}
	return out
}

// HeaderLine returns the column titles laid out like Line.
func HeaderLine(cols []Col) string {
	cells := make([]Cell, len(cols))
	for i, c := range cols {
		cells[i] = Text(c.Title)
	}
	return Line(cols, cells, Plain, nil)
}

// Line lays out one row. Plain spans take the base style. style renders a
// span; nil leaves the text unstyled. A cell that is cut to fit takes the style
// of its first span.
func Line(cols []Col, cells []Cell, base Style, style func(Style, string) string) string {
	var b strings.Builder
	for i, col := range cols {
		if col.Width == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		var cell Cell
		if i < len(cells) {
			cell = cells[i]
		}
		text := cell.plain()
		w := runewidth.StringWidth(text)
		if w > col.Width {
			st := cell[0].Style
			if st == Plain {
				st = base
			}
			cut := runewidth.Truncate(text, col.Width, "…")
			b.WriteString(render(style, st, cut))
			// Cutting before a wide character can leave the text short.
			b.WriteString(strings.Repeat(" ", max(col.Width-runewidth.StringWidth(cut), 0)))
			continue
		}
		pad := strings.Repeat(" ", col.Width-w)
		if col.Right {
			b.WriteString(pad)
		}
		for _, s := range cell {
			st := s.Style
			if st == Plain {
				st = base
			}
			b.WriteString(render(style, st, s.Text))
		}
		if !col.Right {
			b.WriteString(pad)
		}
	}
	return b.String()
}

func render(style func(Style, string) string, st Style, text string) string {
	if style == nil || st == Plain || text == "" {
		return text
	}
	return style(st, text)
}

// Pad fits s into exactly width terminal cells, truncating with an ellipsis
// or padding with spaces; right aligns when right is set.
func Pad(s string, width int, right bool) string {
	if width <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) > width {
		s = runewidth.Truncate(s, width, "…")
	}
	if right {
		return runewidth.FillLeft(s, width)
	}
	return runewidth.FillRight(s, width)
}

// maxMarks is how many combining characters in a row Clean keeps.
const maxMarks = 4

// Clean makes untrusted text safe to print: control characters (including
// escape sequences and newlines), invisible format characters (including
// those that change the text direction), line separators and invalid UTF-8
// become "?". Long runs of combining characters, which take no width, are
// cut.
func Clean(s string) string {
	const joiner = '\u200d' // joins emoji
	marks := 0
	return strings.Map(func(r rune) rune {
		switch {
		case r == joiner, unicode.In(r, unicode.Mn, unicode.Me):
			if marks++; marks > maxMarks {
				return -1
			}
			return r
		case unicode.IsControl(r), r == utf8.RuneError, unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
			marks = 0
			return '?'
		}
		marks = 0
		return r
	}, s)
}

// barWidth is the width of a usage bar in cells.
const barWidth = 5

// bar draws frac (0 to 1) as filled and empty blocks; any usage above zero
// shows at least one filled block.
func bar(frac float64) (filled, empty string) {
	n := int(frac*barWidth + 0.5)
	n = min(max(n, 0), barWidth)
	if n == 0 && frac > 0 {
		n = 1
	}
	return strings.Repeat("█", n), strings.Repeat("░", barWidth-n)
}

// level maps usage as a fraction of a limit to a style.
func level(frac float64) Style {
	switch {
	case frac >= 0.9:
		return Bad
	case frac >= 0.7:
		return Warn
	}
	return Good
}

// sparkline draws values as one block character each, scaled to the largest
// value but never finer than floor, so that noise near zero stays flat.
func sparkline(values []float64, floor float64) string {
	const blocks = "▁▂▃▄▅▆▇█"
	top := floor
	for _, v := range values {
		top = max(top, v)
	}
	var b strings.Builder
	for _, v := range values {
		i := 0
		if top > 0 {
			i = min(max(int(v/top*7+0.5), 0), 7)
		}
		b.WriteString(blocks[i*3 : i*3+3])
	}
	return b.String()
}
