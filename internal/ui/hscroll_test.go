package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/table"
)

func shownCols(cols []table.Col) string {
	var out []string
	for _, c := range cols {
		if c.Width > 0 {
			out = append(out, c.Title)
		}
	}
	return strings.Join(out, ",")
}

func TestColumnsScrollSideways(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 80, Height: 12}, snapshot(60, 30))
	all := len(table.ContainerCols())
	start := shownCols(cs(m).cols)
	if left, right := cs(m).hidden(); left != 0 || right == 0 {
		t.Fatalf("80 columns: hidden %d left, %d right", left, right)
	}
	header := strings.Split(stripANSI(m.View()), "\n")[1]
	if !strings.Contains(header, " › ") || strings.Contains(header, "‹") {
		t.Errorf("header should mark hidden columns on the right only: %q", header)
	}

	seen := map[string]bool{}
	note := func() {
		for _, title := range strings.Split(shownCols(cs(m).cols), ",") {
			seen[title] = true
		}
		if !strings.HasPrefix(shownCols(cs(m).cols), "NAME") {
			t.Fatalf("NAME must stay: %s", shownCols(cs(m).cols))
		}
		wantWidth(t, "scrolled", m, 80)
	}
	note()
	for range all {
		m = send(m, key("right"))
		note()
	}
	if len(seen) != all {
		t.Errorf("scrolling right showed %d of %d columns: %v", len(seen), all, seen)
	}
	if left, right := cs(m).hidden(); left == 0 || right != 0 {
		t.Errorf("at the right end: hidden %d left, %d right", left, right)
	}
	if len(m.stack) != 0 {
		t.Error("right must not open anything")
	}
	for range all {
		m = send(m, key("left"))
	}
	if got := shownCols(cs(m).cols); got != start || len(m.stack) != 0 {
		t.Errorf("back at the left end: %s, want %s", got, start)
	}

	// Widening scrolls back as far as columns fit again.
	m = send(m, key("right"), key("right"), tea.WindowSizeMsg{Width: 300, Height: 12})
	if left, right := cs(m).hidden(); left != 0 || right != 0 {
		t.Errorf("300 columns: hidden %d left, %d right", left, right)
	}
	if header := strings.Split(stripANSI(m.View()), "\n")[1]; strings.ContainsAny(header, "‹›") {
		t.Errorf("no marks when everything fits: %q", header)
	}
}

func TestSidewaysWheelAndFlatKey(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 80, Height: 12}, snapshot(60, 30))
	wheel := func(b tea.MouseButton, shift, alt bool) tea.MouseMsg {
		return tea.MouseMsg{X: 10, Y: 5, Button: b, Action: tea.MouseActionPress, Shift: shift, Alt: alt}
	}
	m = send(m, wheel(tea.MouseButtonWheelDown, true, false), wheel(tea.MouseButtonWheelRight, false, false), wheel(tea.MouseButtonWheelDown, false, true))
	if left, _ := cs(m).hidden(); left != 3 || cs(m).list.shown {
		t.Errorf("three sideways notches: %d columns scrolled, cursor shown %v", left, cs(m).list.shown)
	}
	m = send(m, wheel(tea.MouseButtonWheelUp, true, false), wheel(tea.MouseButtonWheelLeft, false, false))
	if left, _ := cs(m).hidden(); left != 1 {
		t.Errorf("two notches back: %d columns scrolled", left)
	}

	if m = send(m, key("f")); !cs(m).opts.Flat {
		t.Error("f should switch to the flat list")
	}
	if m = send(m, key("f")); cs(m).opts.Flat {
		t.Error("f should switch back to the tree")
	}
}
