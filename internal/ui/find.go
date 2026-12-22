package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/table"
)

// finder is the search of a screen of text lines: "/" asks for a pattern,
// n and N put the cursor on the next and previous line containing it,
// ignoring case.
type finder struct {
	search filter
	notice string // why the last jump went nowhere
	hits   int    // matching lines at the last count
}

func (f *finder) needle() string { return strings.ToLower(f.search.text) }

// count updates the number of matching lines.
func (f *finder) count(texts []string) {
	f.hits = 0
	if needle := f.needle(); needle != "" {
		for _, t := range texts {
			if strings.Contains(strings.ToLower(t), needle) {
				f.hits++
			}
		}
	}
}

// key handles the search keys for the lines texts under cursor l and says
// whether it used the key.
func (f *finder) key(msg tea.KeyMsg, texts []string, l *list) bool {
	f.notice = ""
	if f.search.typing {
		f.search.key(msg)
		if msg.Type == tea.KeyEnter && f.search.text != "" {
			// The current line itself may be the match.
			f.jump(texts, l, max(l.index(), l.offset)-1, 1)
		}
		return true
	}
	switch msg.String() {
	case "/":
		f.search.typing = true
	case "esc":
		if f.search.text == "" {
			return false
		}
		f.search.text = ""
	case "n", "N":
		if f.search.text == "" {
			return false
		}
		from, step := l.index(), 1
		if msg.String() == "N" {
			step = -1
		}
		if from < 0 { // hidden: start at the edge of what is visible
			from = l.offset - 1
			if step < 0 {
				from = len(texts)
			}
		}
		f.jump(texts, l, from, step)
	default:
		return false
	}
	return true
}

// jump puts the cursor on the first match after line i in the direction of
// step, 1 or -1.
func (f *finder) jump(texts []string, l *list, i, step int) {
	needle := f.needle()
	for i += step; i >= 0 && i < len(texts) && i < len(l.keys); i += step {
		if strings.Contains(strings.ToLower(texts[i]), needle) {
			l.shown, l.cursor, l.key = true, i, l.keys[i]
			return
		}
	}
	f.count(texts)
	switch {
	case f.hits == 0:
		f.notice = "no match"
	case step > 0:
		f.notice = "no match below"
	default:
		f.notice = "no match above"
	}
}

// title is the note for the screen's title, "" without a search.
func (f *finder) title() string {
	if f.search.text == "" {
		return ""
	}
	unit := "matches"
	if f.hits == 1 {
		unit = "match"
	}
	return fmt.Sprintf("  search: %s (%d %s)", f.search.text, f.hits, unit)
}

// help returns the last line: the prompt while typing, else a notice or hints.
func (f *finder) help(hints string) string {
	switch {
	case f.search.typing:
		return f.search.prompt("search")
	case f.notice != "":
		return f.notice
	}
	return hints
}

// cellText returns the text of a cell without styles.
func cellText(cell table.Cell) string {
	var b strings.Builder
	for _, span := range cell {
		b.WriteString(span.Text)
	}
	return b.String()
}

// foundLine renders a line of one cell with the matches of needle (in lower
// case) set apart, also in the selected line. A line too long for the screen
// loses its other styles.
func (m *Model) foundLine(cell table.Cell, base table.Style, selected bool, needle string) string {
	text := cellText(cell)
	found := matches(text, needle)
	if len(found) == 0 {
		return m.row(lineCols(m.width), []table.Cell{cell}, base, selected)
	}
	var spans []table.Span
	if width := runewidth.StringWidth(text); width > m.width {
		spans = highlight(text, found, m.width)
	} else {
		spans = append(mark(cell, found), table.Span{Text: strings.Repeat(" ", m.width-width)})
	}
	var b strings.Builder
	for _, span := range spans {
		style := span.Style
		if style == table.Plain {
			style = base
		}
		switch {
		case span.Text == "":
		case selected && style != styleMatch:
			b.WriteString(styleSelected.Render(span.Text))
		case style == table.Plain:
			b.WriteString(span.Text)
		default:
			b.WriteString(styled(style, span.Text))
		}
	}
	return b.String()
}

// mark returns cell with the byte ranges found, counted over its whole text,
// in the match style.
func mark(cell table.Cell, found [][2]int) []table.Span {
	var out []table.Span
	at := 0 // offset of the current span in the cell's text
	for _, span := range cell {
		end := at + len(span.Text)
		pos := at
		for _, f := range found {
			from, to := max(f[0], pos), min(f[1], end)
			if from >= to {
				continue
			}
			out = append(out,
				table.Span{Text: span.Text[pos-at : from-at], Style: span.Style},
				table.Span{Text: span.Text[from-at : to-at], Style: styleMatch})
			pos = to
		}
		out = append(out, table.Span{Text: span.Text[pos-at:], Style: span.Style})
		at = end
	}
	return out
}
