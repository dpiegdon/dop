package ui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/table"
)

// hscroll scrolls a table's columns sideways when they do not all fit.
// Unscrolled, the least important columns are dropped (table.Fit). Scrolled
// by skip, the first column is followed by the columns after the skipped
// ones, in order, as many as fit.
type hscroll struct {
	skip        int
	left, right int // columns hidden to either side at the last fit
}

// fit lays cols out for width cells. It scrolls back as far as the last
// column stays visible, so widening the terminal needs no key.
func (h *hscroll) fit(cols []table.Col, width int) []table.Col {
	h.skip = min(h.skip, max(len(cols)-2, 0))
	out, right := h.layout(cols, width)
	for h.skip > 0 && right == 0 {
		h.skip--
		prev, prevRight := h.layout(cols, width)
		if prevRight > 0 {
			h.skip++
			break
		}
		out = prev
	}
	h.left, h.right = h.skip, right
	return out
}

// layout fits cols at the current skip and counts the columns that are
// hidden without being skipped.
func (h *hscroll) layout(cols []table.Col, width int) (out []table.Col, right int) {
	in := make([]table.Col, len(cols))
	copy(in, cols)
	if h.skip > 0 {
		used := in[0].Width
		for i := 1; i < len(in); i++ {
			if used += in[i].Width + 1; i <= h.skip || used > width {
				if i <= h.skip {
					used -= in[i].Width + 1
				} else {
					used = width + 1 // nothing after the first that does not fit
				}
				in[i].Width = 0
			}
		}
	}
	out = table.Fit(in, width)
	for i := h.skip + 1; i < len(cols); i++ {
		if cols[i].Width > 0 && out[i].Width == 0 {
			right++
		}
	}
	return out, right
}

// key handles left and right; the caller refreshes when it reports true.
func (h *hscroll) key(msg tea.KeyMsg) bool {
	switch msg.String() {
	case "left":
		h.skip = max(h.skip-1, 0)
	case "right":
		if h.right > 0 {
			h.skip++
		}
	default:
		return false
	}
	return true
}

// scroller is implemented by screens whose columns scroll sideways.
type scroller interface {
	// hidden returns the number of columns hidden to the left and right.
	hidden() (left, right int)
}

func (s *containers) hidden() (int, int) { return s.scroll.left, s.scroll.right }
func (s *procs) hidden() (int, int)      { return s.scroll.left, s.scroll.right }
func (s *resources) hidden() (int, int)  { return s.scroll.left, s.scroll.right }
