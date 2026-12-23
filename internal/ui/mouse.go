package ui

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/table"
)

const (
	// doubleClick is the longest gap between the clicks of a double click.
	doubleClick = 400 * time.Millisecond
	// textWheelStep is how many lines one wheel notch scrolls a screen of
	// text; in lists a notch moves the cursor by one row.
	textWheelStep = 3
)

// pointable is implemented by screens whose rows can be clicked.
type pointable interface {
	rowList() *list
}

// folder is implemented by screens with foldable rows.
type folder interface {
	// foldColumn returns the column of row i's fold marker, -1 if the row
	// does not fold.
	foldColumn(i int) int
}

func (s *containers) rowList() *list { return &s.list }
func (s *procs) rowList() *list      { return &s.list }
func (s *resources) rowList() *list  { return &s.list }
func (s *detail) rowList() *list     { return &s.list }
func (s *raw) rowList() *list        { return &s.list }
func (s *help) rowList() *list       { return &s.list }

func (s *containers) foldColumn(i int) int {
	if r := s.rows[i]; r.Kind == table.RowGroup && !s.opts.Flat {
		return 4 * r.Depth
	}
	return -1
}

func (s *resources) foldColumn(i int) int {
	if s.grouped && s.rows[i].ID == "" {
		return 0
	}
	return -1
}

// click remembers the last left click, to recognise a double click.
type click struct {
	at  time.Time
	key string
}

// mouse handles a button press or a wheel notch.
func (m *Model) mouse(msg tea.MouseMsg) tea.Cmd {
	if msg.Action != tea.MouseActionPress {
		return nil
	}
	press := func(t tea.KeyType) tea.Cmd { return m.key(tea.KeyMsg{Type: t}) }
	switch msg.Button {
	case tea.MouseButtonWheelLeft:
		return press(tea.KeyLeft)
	case tea.MouseButtonWheelRight:
		return press(tea.KeyRight)
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		down := msg.Button == tea.MouseButtonWheelDown
		if msg.Shift || msg.Alt {
			// Sideways, for mice without a horizontal wheel.
			if down {
				return press(tea.KeyRight)
			}
			return press(tea.KeyLeft)
		}
		if msg.Y == 0 && len(m.stack) == 0 {
			step := view(1)
			if !down {
				step = numViews - 1
			}
			m.show((m.current + step) % numViews)
			return nil
		}
		step := 1
		switch m.top().(type) {
		case *logs, *raw, *help:
			step = textWheelStep
		}
		for range step {
			if down {
				m.issue(press(tea.KeyDown))
			} else {
				m.issue(press(tea.KeyUp))
			}
		}
	case tea.MouseButtonRight:
		return press(tea.KeyEsc)
	case tea.MouseButtonLeft:
		if msg.Y == 0 {
			if v, ok := m.tabAt(msg.X); ok {
				m.show(v)
			}
			return nil
		}
		if msg.Y == m.firstRow()-1 {
			m.clickHeader(msg.X)
			return nil
		}
		if msg.Y == m.height-1 {
			return m.clickHint(msg.X)
		}
		return m.clickRow(msg.X, msg.Y)
	}
	return nil
}

// clickRow puts the cursor on the body row at screen line y. A click on a
// fold marker folds the row; a second click soon after the first acts as
// enter.
func (m *Model) clickRow(x, y int) tea.Cmd {
	top := m.top()
	p, ok := top.(pointable)
	if !ok {
		return nil
	}
	first := m.firstRow()
	l := p.rowList()
	i := l.offset + y - first
	if y < first || y >= first+m.bodyHeight() || i >= len(l.keys) {
		return nil
	}
	l.shown, l.cursor, l.key = true, i, l.keys[i]
	now := time.Now()
	double := m.lastClick.key == l.key && now.Sub(m.lastClick.at) <= doubleClick
	m.lastClick = click{at: now, key: l.key}
	top.refresh(m)
	if f, ok := top.(folder); ok && !double {
		if col := f.foldColumn(i); col >= 0 && x >= col && x <= col+1 {
			return m.key(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
		}
	}
	if double {
		m.lastClick = click{}
		return m.key(tea.KeyMsg{Type: tea.KeyEnter})
	}
	return nil
}

// firstRow returns the screen line of the first body row.
func (m *Model) firstRow() int {
	first := 1 // below the title
	if m.snap.Err != nil {
		first++
	}
	if m.top().header(m) != "" {
		first++
	}
	return first
}

// clickHeader sorts by the column whose title is at column x, or reverses
// the order if it is the sort column already.
func (m *Model) clickHeader(x int) {
	top := m.top()
	s, ok := top.(sorted)
	if !ok || top.header(m) == "" {
		return
	}
	cols, _, _ := s.sortColumn()
	at := 0
	for _, c := range cols {
		if c.Width == 0 {
			continue
		}
		if x >= at && x < at+c.Width {
			if s.sortBy(c.Title) {
				top.refresh(m)
			}
			return
		}
		at += c.Width + 1
	}
}

// tabAt returns the top-level list whose tab in the title is at column x.
func (m *Model) tabAt(x int) (view, bool) {
	if len(m.stack) > 0 {
		return 0, false
	}
	const lead = "dop  "
	title := m.top().title(m)
	short := !strings.HasPrefix(title, lead+m.tabs(false))
	at := runewidth.StringWidth(lead)
	for v := range numViews {
		name := tabName(v, v == m.current)
		if short && v != m.current {
			name = name[:1]
		}
		if w := runewidth.StringWidth(name); x >= at && x < at+w {
			return v, true
		} else {
			at += w + 1
		}
	}
	return 0, false
}

// clickHint presses the key of the hint at column x of the last line. In
// a hint for two keys, such as "↑↓ move", each key is its own target and
// the description belongs to the second.
func (m *Model) clickHint(x int) tea.Cmd {
	top := m.top()
	if top.capturing() {
		return nil
	}
	col := 0
	for item := range strings.SplitSeq(m.fit(top.help(m)), "  ") {
		start := col + len(item) - len(strings.TrimLeft(item, " "))
		col += runewidth.StringWidth(item) + 2
		if x < start || x >= col-2 {
			continue
		}
		keys, _, _ := strings.Cut(strings.TrimSpace(item), " ")
		if msg, ok := hintKey(keys, x-start); ok {
			return m.key(msg)
		}
		return nil
	}
	return nil
}

// hintKey returns the key press a hint's key text stands for, clicked at
// cell at; false if it names no key.
func hintKey(keys string, at int) (tea.KeyMsg, bool) {
	switch keys {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}, true
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}, true
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}, true
	case "↑↓":
		if at == 0 {
			return tea.KeyMsg{Type: tea.KeyUp}, true
		}
		return tea.KeyMsg{Type: tea.KeyDown}, true
	}
	r := []rune(keys)
	switch {
	case len(r) == 2 && keys == "<>":
		r = r[min(at, 1):][:1]
	case len(r) != 1:
		return tea.KeyMsg{}, false
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: r}, true
}
