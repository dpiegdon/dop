package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/table"
)

func mouseAt(x, y int, b tea.MouseButton) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Button: b, Action: tea.MouseActionPress}
}

func leftClick(x, y int) tea.MouseMsg { return mouseAt(x, y, tea.MouseButtonLeft) }

func mouseModel(width int) Model {
	return send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: width, Height: 14}, snapshot(60, 30))
}

func TestMouseSelectsAndOpens(t *testing.T) {
	m := mouseModel(140)
	c := cs(m)
	if c.list.shown {
		t.Fatal("the cursor starts hidden")
	}
	// Body rows start below title and header.
	row := 1
	for row < len(c.rows) && c.rows[row].Kind != table.RowContainer {
		row++
	}
	m = send(m, leftClick(30, 2+row))
	if c = cs(m); c.list.index() != row || len(m.stack) != 0 {
		t.Fatalf("click: cursor %d, stack %d; want row %d", c.list.index(), len(m.stack), row)
	}
	m = send(m, leftClick(30, 2+row))
	if _, ok := m.top().(*procs); !ok {
		t.Fatalf("a double click should open the processes, got %T", m.top())
	}
	m = send(m, mouseAt(5, 5, tea.MouseButtonRight))
	if len(m.stack) != 0 {
		t.Error("the right button should go back")
	}
	// Releases and clicks below the rows do nothing.
	before := cs(m).list.index()
	m = send(m, tea.MouseMsg{X: 3, Y: 3, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease}, leftClick(3, 12))
	if cs(m).list.index() != before || len(m.stack) != 0 {
		t.Error("a release or a click outside the rows must not act")
	}
}

func TestMouseFolds(t *testing.T) {
	m := mouseModel(140)
	rows := len(cs(m).rows)
	if cs(m).rows[0].Kind != table.RowGroup {
		t.Fatal("the first row should be a group")
	}
	m = send(m, leftClick(20, 2)) // on the name: select only
	if c := cs(m); len(c.rows) != rows || c.list.index() != 0 {
		t.Fatalf("a click on a group's name selects it: %d rows, cursor %d", len(c.rows), c.list.index())
	}
	m.lastClick = click{}
	m = send(m, leftClick(0, 2)) // on the marker
	if len(cs(m).rows) >= rows {
		t.Error("a click on the marker should fold the group")
	}
	m.lastClick = click{}
	m = send(m, leftClick(1, 2))
	if len(cs(m).rows) != rows {
		t.Error("a second click on the marker should unfold it")
	}
	m.lastClick = click{}
	m = send(m, leftClick(20, 2), leftClick(20, 2)) // double click: enter folds
	if len(cs(m).rows) >= rows {
		t.Error("a double click on a group should fold it")
	}
}

func TestMouseWheel(t *testing.T) {
	m := mouseModel(140)
	m = send(m, mouseAt(10, 5, tea.MouseButtonWheelDown))
	if i := cs(m).list.index(); i != 0 {
		t.Errorf("wheel down from hidden: cursor %d, want 0", i)
	}
	m = send(m, mouseAt(10, 5, tea.MouseButtonWheelDown))
	if i := cs(m).list.index(); i != 1 {
		t.Errorf("a second notch: cursor %d, want 1", i)
	}
	m = send(m, mouseAt(10, 5, tea.MouseButtonWheelUp))
	m = send(m, mouseAt(10, 5, tea.MouseButtonWheelUp))
	if cs(m).list.shown {
		t.Error("wheel up past the first row hides the cursor")
	}
	m = send(m, mouseAt(10, 0, tea.MouseButtonWheelDown))
	if m.current != viewNetworks {
		t.Errorf("wheel down on the title: view %d", m.current)
	}
	m = send(m, mouseAt(10, 0, tea.MouseButtonWheelUp), mouseAt(10, 0, tea.MouseButtonWheelUp))
	if m.current != viewImages {
		t.Errorf("wheel up on the title wraps: view %d", m.current)
	}
}

func TestMouseTabs(t *testing.T) {
	for _, width := range []int{140, 60} { // long and short tabs
		m := mouseModel(width)
		for _, v := range []view{viewImages, viewNetworks, viewVolumes, viewContainers} {
			title := stripANSI(m.View())
			want := tabName(v, false)
			if width == 60 {
				want = want[:1]
			}
			x := -1
			for i := 5; i+len(want) <= len(title); i++ {
				if title[i:i+len(want)] == want && title[i-1] == ' ' {
					x = i
					break
				}
			}
			if x < 0 {
				t.Fatalf("width %d: no tab %q in %q", width, want, title[:60])
			}
			if m = send(m, leftClick(x, 0)); m.current != v {
				t.Errorf("width %d: click on %q at %d gave view %d", width, want, x, m.current)
			}
		}
		m = send(m, leftClick(1, 0), leftClick(width-1, 0))
		if m.current != viewContainers {
			t.Errorf("width %d: a click beside the tabs changed the view", width)
		}
	}
}

// columnEnd returns the last screen column of the column called title.
func columnEnd(t *testing.T, m Model, title string) int {
	t.Helper()
	cols, _, _ := m.top().(sorted).sortColumn()
	at := 0
	for _, c := range cols {
		if c.Width == 0 {
			continue
		}
		if c.Title == title {
			return at + c.Width - 1
		}
		at += c.Width + 1
	}
	t.Fatalf("no column %q", title)
	return 0
}

func TestMouseSortsByColumn(t *testing.T) {
	m := mouseModel(140)
	column := func(title string) int {
		t.Helper()
		return columnEnd(t, m, title)
	}
	m = send(m, leftClick(column("MEM"), 1))
	if c := cs(m); c.opts.Sort != table.SortMem || c.opts.Reverse {
		t.Fatalf("click on MEM: sort %v, reverse %v", c.opts.Sort, c.opts.Reverse)
	}
	m = send(m, leftClick(column("MEM"), 1))
	if c := cs(m); c.opts.Sort != table.SortMem || !c.opts.Reverse {
		t.Errorf("second click on MEM: sort %v, reverse %v", c.opts.Sort, c.opts.Reverse)
	}
	m = send(m, leftClick(column("NAME"), 1))
	if c := cs(m); c.opts.Sort != table.SortName || c.opts.Reverse {
		t.Errorf("click on NAME: sort %v, reverse %v", c.opts.Sort, c.opts.Reverse)
	}
	m = send(m, leftClick(column("STATE"), 1)) // does not sort
	if c := cs(m); c.opts.Sort != table.SortName || c.opts.Reverse || len(m.stack) != 0 {
		t.Errorf("click on STATE: sort %v, reverse %v", c.opts.Sort, c.opts.Reverse)
	}
	// In a totals mode the CPU column is called TIME.
	m = send(m, key("a"))
	m = send(m, leftClick(column("TIME"), 1))
	if c := cs(m); c.opts.Sort != table.SortCPU {
		t.Errorf("click on TIME: sort %v", c.opts.Sort)
	}
}

func TestMouseSortsResources(t *testing.T) {
	for _, tt := range []struct{ view, title, first, second string }{
		{"2", "CTRS", "CTRS↓", "CTRS↑"},
		{"2", "TRAFFIC rx/tx", "TRAFFIC rx/tx↓", "TRAFFIC rx/tx↑"},
		{"2", "NAME", "NAME↓", "NAME↑"}, // the sort column already
		{"3", "SIZE", "SIZE↓", "SIZE↑"},
		{"3", "USED BY", "USED BY↓", "USED BY↑"},
		{"4", "SIZE", "SIZE↓", "SIZE↑"},
		{"4", "AGE", "AGE↑", "AGE↓"},
		{"4", "CTRS", "CTRS↓", "CTRS↑"},
		{"4", "STATUS", "IMAGE↑", "IMAGE↑"}, // does not sort
	} {
		m := openResources(Deps{}, 140, tt.view)
		for _, want := range []string{tt.first, tt.second} {
			m = send(m, leftClick(columnEnd(t, m, tt.title), 1))
			if _, header := titleAndHeader(m); !strings.Contains(header, want) {
				t.Errorf("view %s, click on %s: header %q, want %q", tt.view, tt.title, header, want)
			}
		}
	}
	// A new column starts in its natural order.
	m := openResources(Deps{}, 140, "3", "r")
	m = send(m, leftClick(columnEnd(t, m, "SIZE"), 1))
	if s := rs(m); s.opts.Sort != table.ResourceSize || s.opts.Reverse {
		t.Errorf("click on SIZE: sort %v, reverse %v", s.opts.Sort, s.opts.Reverse)
	}
}

// hintAt returns the column of text in the last line, plus off.
func hintAt(t *testing.T, m Model, text string, off int) tea.MouseMsg {
	t.Helper()
	lines := strings.Split(m.View(), "\n")
	last := stripANSI(lines[len(lines)-1])
	i := strings.Index(last, text)
	if i < 0 {
		t.Fatalf("last line lacks %q: %q", text, last)
	}
	return leftClick(runewidth.StringWidth(last[:i])+off, len(lines)-1)
}

func TestMouseHints(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 14}, snapshot(60, 30))
	m = send(m, hintAt(t, m, "a totals", 4))
	if m.totals.Mode != table.SinceSwitch {
		t.Errorf("click on the description of a: mode %v", m.totals.Mode)
	}
	m = send(m, hintAt(t, m, "<> sort", 1))
	if got := cs(m).opts.Sort; got != table.SortCPU {
		t.Errorf("click on >: sort %v", got)
	}
	m = send(m, hintAt(t, m, "<> sort", 0))
	if got := cs(m).opts.Sort; got != table.SortName {
		t.Errorf("click on <: sort %v", got)
	}
	// Between hints, and on text that is no hint, nothing happens.
	before := m.View()
	m = send(m, hintAt(t, m, "a totals", -1), hintAt(t, m, "a totals", 8))
	if m.View() != before {
		t.Error("a click between hints changed the view")
	}

	// With a filter in front the hints still line up.
	m = send(m, key("/"), key("s"))
	if m = send(m, hintAt(t, m, "enter keep", 0)); !m.top().capturing() {
		t.Fatal("a click while typing must do nothing")
	}
	m = send(m, key("enter"))
	m = send(m, hintAt(t, m, "filter: s", 0))
	if cs(m).filter.text != "s" || len(m.stack) != 0 {
		t.Error("a click on the filter note must do nothing")
	}
	m = send(m, hintAt(t, m, "? help", 0))
	if _, ok := m.top().(*help); !ok {
		t.Fatalf("click on ?: %T", m.top())
	}
	if m = send(m, hintAt(t, m, "q back", 3)); len(m.stack) != 0 {
		t.Error("click on q back in the help screen")
	}

	m = send(m, key("esc"), key("t"), key("down"))
	m = send(m, hintAt(t, m, "enter procs", 0))
	if _, ok := m.top().(*procs); !ok {
		t.Fatalf("click on enter: %T", m.top())
	}
}

func TestHintKey(t *testing.T) {
	for _, tt := range []struct {
		keys string
		at   int
		want string
	}{
		{"↑↓", 0, "up"}, {"↑↓", 1, "down"}, {"↑↓", 5, "down"}, {"<>", 0, "<"}, {"<>", 4, ">"},
		{"enter", 2, "enter"}, {"space", 0, " "}, {"tab", 0, "tab"}, {"T", 0, "T"}, {"&", 0, "&"},
		{"no", 0, ""}, {"filter:", 0, ""}, {"", 0, ""},
	} {
		msg, ok := hintKey(tt.keys, tt.at)
		if got := msg.String(); ok != (tt.want != "") || ok && got != tt.want {
			t.Errorf("hintKey(%q, %d) = %q, %v; want %q", tt.keys, tt.at, got, ok, tt.want)
		}
	}
}
