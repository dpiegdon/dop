package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

// openContainers returns a container table with the rows shop, a, b,
// (standalone), solo in a terminal of the given height.
func openContainers(height int) Model {
	return send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: height}, snapshot(60, 30))
}

func press(m Model, keys ...string) Model {
	for _, k := range keys {
		m = send(m, key(k))
	}
	return m
}

func wantHidden(t *testing.T, when string, l *list) {
	t.Helper()
	if l.shown || l.key != "" || l.index() != -1 || l.offset != 0 {
		t.Errorf("%s: shown %v, key %q, index %d, offset %d; want a hidden cursor at the top",
			when, l.shown, l.key, l.index(), l.offset)
	}
	for i := range l.keys {
		if l.is(i) {
			t.Errorf("%s: row %d counts as selected", when, i)
		}
	}
}

func wantCursor(t *testing.T, when string, l *list, row int) {
	t.Helper()
	if !l.shown || l.index() != row || !l.is(row) || l.key != l.keys[row] {
		t.Errorf("%s: shown %v, index %d, key %q; want row %d of %q", when, l.shown, l.index(), l.key, row, l.keys)
	}
}

func TestCursorShowAndHide(t *testing.T) {
	lists := []struct {
		name string
		open func() Model
		list func(Model) *list
	}{
		{"containers", func() Model { return openContainers(12) }, func(m Model) *list { return &cs(m).list }},
		{"networks", func() Model { return openResources(Deps{}, 140, "2") }, func(m Model) *list { return &m.top().(*resources).list }},
		{"processes", func() Model {
			m, _ := openProcs(t, 140)
			return send(m, procSnapshot(30, 10))
		}, func(m Model) *list { return &ps(m).list }},
		{"detail", func() Model { return openDetail(Deps{}, docker.KindNetwork, frontID) }, func(m Model) *list { return &m.top().(*detail).list }},
	}
	for _, tt := range lists {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.open()
			wantHidden(t, "initially", tt.list(m))
			for _, k := range []string{"up", "k", "pgup", "home", "g"} {
				m = press(m, k)
				wantHidden(t, k+" while hidden", tt.list(m))
			}
			for _, k := range []string{"down", "j"} {
				m = press(m, k)
				wantCursor(t, "first "+k, tt.list(m), 0)
				m = press(m, "up")
				wantHidden(t, "up from the first row", tt.list(m))
			}
			for _, k := range []string{"end", "G"} {
				m = press(tt.open(), k)
				wantCursor(t, k+" while hidden", tt.list(m), len(tt.list(m).keys)-1)
			}
			m = tt.open()
			m = press(m, "down", "down")
			wantCursor(t, "second down", tt.list(m), 1)
			m = press(m, "up")
			wantCursor(t, "up from the second row", tt.list(m), 0)
			m = press(m, "G")
			wantCursor(t, "G with a shown cursor", tt.list(m), len(tt.list(m).keys)-1)
			m = press(m, "g")
			wantCursor(t, "g with a shown cursor", tt.list(m), 0)
		})
	}
}

// A hidden cursor counts as sitting just above the first row.
func TestPageDownFromHiddenCursor(t *testing.T) {
	// Height 5 leaves two table rows.
	m := press(openContainers(5), "pgdown")
	wantCursor(t, "first page", &cs(m).list, 1)
	if cs(m).list.offset != 0 {
		t.Errorf("offset %d after the first page, want 0", cs(m).list.offset)
	}
	m = press(m, "pgdown")
	wantCursor(t, "second page", &cs(m).list, 3)
	m = press(m, "pgup", "pgup")
	wantCursor(t, "back up", &cs(m).list, 0)
	m = press(m, "pgup")
	wantHidden(t, "page up from the first row", &cs(m).list)
}

func TestHiddenCursorHasNoCurrentRow(t *testing.T) {
	keys := []string{"enter", "right", "l", "i", " "}

	m := openContainers(12)
	before := rowNames(m)
	for _, k := range keys {
		m = press(m, k)
		if len(m.stack) != 0 || rowNames(m) != before {
			t.Fatalf("containers: %q changed something: %d screens, rows %s", k, len(m.stack), rowNames(m))
		}
		wantHidden(t, "containers: "+k, &cs(m).list)
	}

	for _, view := range []string{"2", "3", "4"} {
		m := openResources(Deps{}, 140, view)
		s := m.top().(*resources)
		n := len(s.rows)
		for _, k := range keys {
			m = press(m, k)
			if len(m.stack) != 0 || len(s.rows) != n {
				t.Fatalf("%s: %q changed something: %d screens, %d rows, want %d", s.kind, k, len(m.stack), len(s.rows), n)
			}
			wantHidden(t, string(s.kind)+": "+k, &s.list)
		}
	}

	// The image has a link to its container, but no line is current.
	m = openDetail(Deps{}, docker.KindImage, pgImage)
	for _, k := range []string{"enter", "right", "l"} {
		if m = press(m, k); len(m.stack) != 1 {
			t.Fatalf("detail: %q opened something", k)
		}
	}
}

func TestEscHidesCursorOnTopLevelLists(t *testing.T) {
	m := press(openContainers(12), "down", "down", "esc")
	wantHidden(t, "containers", &cs(m).list)

	for _, view := range []string{"2", "3", "4"} {
		m := openResources(Deps{}, 140, view, "down", "down", "esc")
		s, ok := m.top().(*resources)
		if !ok {
			t.Fatalf("esc left %T in front", m.top())
		}
		wantHidden(t, string(s.kind), &s.list)
	}
}

func TestEscClearsFilterBeforeHidingCursor(t *testing.T) {
	m := press(openContainers(12), "/", "shop", "enter", "down")
	wantCursor(t, "filtered", &cs(m).list, 0)
	m = press(m, "esc")
	if cs(m).filter.text != "" {
		t.Errorf("first esc left the filter %q", cs(m).filter.text)
	}
	wantCursor(t, "after the first esc", &cs(m).list, 0)
	m = press(m, "esc")
	wantHidden(t, "after the second esc", &cs(m).list)

	m = openResources(Deps{}, 140, "2", "/", "shop", "enter", "down", "esc")
	s := m.top().(*resources)
	if s.filter.text != "" {
		t.Errorf("networks: first esc left the filter %q", s.filter.text)
	}
	wantCursor(t, "networks after the first esc", &s.list, 0)
	press(m, "esc")
	wantHidden(t, "networks after the second esc", &s.list)
}

func TestEscPopsProcsWithShownCursor(t *testing.T) {
	m, _ := openProcs(t, 140)
	m = press(send(m, procSnapshot(30, 10)), "down")
	wantCursor(t, "processes", &ps(m).list, 0)
	m = press(m, "esc")
	if len(m.stack) != 0 {
		t.Fatalf("esc left %T in front", m.top())
	}
	// The container list still has its cursor on the row that was opened.
	wantCursor(t, "containers", &cs(m).list, 2)
}

func TestHiddenCursorSurvivesSnapshots(t *testing.T) {
	m := send(New(table.Options{Sort: table.SortCPU, Flat: true}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 5}, snapshot(60, 30))
	for _, snap := range []SnapshotMsg{snapshot(10, 90), {}, snapshot(60, 30)} {
		m = send(m, snap)
		wantHidden(t, "new snapshot", &cs(m).list)
	}
	m = send(press(m, "down", "esc"), snapshot(10, 90))
	wantHidden(t, "new snapshot after hiding", &cs(m).list)

	m = openResources(Deps{}, 140, "2")
	m = send(m, resourceSnapshot())
	wantHidden(t, "networks", &m.top().(*resources).list)

	m, _ = openProcs(t, 140)
	m = send(m, procSnapshot(30, 10), procSnapshot(10, 30))
	wantHidden(t, "processes", &ps(m).list)
}

func TestHidingScrollsToTop(t *testing.T) {
	// Height 5 leaves two table rows.
	m := press(openContainers(5), "G")
	if cs(m).list.offset != 3 {
		t.Fatalf("offset %d at the last of 5 rows, want 3", cs(m).list.offset)
	}
	m = press(m, "esc")
	wantHidden(t, "esc", &cs(m).list)
	wantView(t, m, "2/2 up")
	rejectView(t, m, "solo")
	m = press(m, "down")
	wantCursor(t, "down after hiding", &cs(m).list, 0)
}

func TestShownCursorFollowsRow(t *testing.T) {
	m := send(New(table.Options{Sort: table.SortCPU, Flat: true}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))
	m = send(press(m, "down"), snapshot(10, 90)) // shop-b overtakes shop-a
	wantCursor(t, "after the re-sort", &cs(m).list, 1)
	if got := cs(m).current().Name; got != "shop-a" {
		t.Errorf("cursor on %q, want shop-a", got)
	}
}

func TestHeaderMarksSortColumnAndTitleMarksView(t *testing.T) {
	m := send(New(table.Options{Sort: table.SortCPU}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))
	lines := strings.Split(m.View(), "\n")
	if !strings.Contains(lines[0], "[1 containers] 2 networks") {
		t.Errorf("title should bracket the current view: %q", lines[0])
	}
	if !strings.Contains(lines[1], "CPU%↓") || strings.Contains(lines[1], "MEM↓") || len([]rune(lines[1])) != 140 {
		t.Errorf("header should mark only the sort column and fill the width: %q", lines[1])
	}
	m = send(m, key(">"), key("r"), key("2"))
	if title := strings.Split(m.View(), "\n")[0]; !strings.Contains(title, "1 containers [2 networks]") {
		t.Errorf("title after switching views: %q", title)
	}
	m = send(m, key("1"))
	if header := strings.Split(m.View(), "\n")[1]; !strings.Contains(header, "MEM↑") || strings.Contains(header, "CPU%↓") {
		t.Errorf("header after changing sort: %q", header)
	}
}

func TestThrottleHoldAndOOMReset(t *testing.T) {
	mark := func(m Model, name string) (throttled, oom bool) {
		for i := range cs(m).rows {
			if r := &cs(m).rows[i]; r.Name == name {
				return r.Metrics.Throttled > 0, r.Metrics.OOMKills > 0
			}
		}
		t.Fatalf("no row %q in %s", name, rowNames(m))
		return
	}
	// at returns a snapshot dt after the first, with shop-a throttled or
	// not and with the given OOM kill counts for shop-a and shop-b.
	at := func(dt time.Duration, throttled uint64, oomA, oomB uint64) SnapshotMsg {
		s := snapshot(60, 30)
		s.Time = s.Time.Add(dt)
		s.Entries[0].M.Throttled, s.Entries[0].M.OOMKills = throttled, oomA
		s.Entries[1].M.OOMKills = oomB
		return s
	}
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, at(0, 3, 2, 1))
	if th, oom := mark(m, "a"); !th || !oom {
		t.Fatalf("a: throttled %v oom %v, want both", th, oom)
	}
	if th, _ := mark(m, "shop"); !th {
		t.Error("the project row should carry its member's marker")
	}

	m = send(m, at(9*time.Second, 0, 2, 1))
	if th, _ := mark(m, "a"); !th {
		t.Error("the throttle marker should be held for 10s")
	}
	m = send(m, at(11*time.Second, 0, 2, 1))
	if th, oom := mark(m, "a"); th || !oom {
		t.Errorf("after 11s: throttled %v oom %v, want only oom", th, oom)
	}

	// c at a container row clears only that container.
	m = send(m, key("down"), key("down"), key("c"))
	if _, oom := mark(m, "a"); oom {
		t.Error("c should clear the marker of the row at the cursor")
	}
	if _, oom := mark(m, "b"); !oom {
		t.Error("c at one row must not clear another")
	}
	// A further kill shows again; a restart (count back to zero) does not.
	m = send(m, at(12*time.Second, 0, 3, 1))
	if _, oom := mark(m, "a"); !oom {
		t.Error("a new OOM kill should show again")
	}
	m = send(m, key("c"), at(13*time.Second, 0, 0, 1), at(14*time.Second, 0, 1, 1))
	if _, oom := mark(m, "a"); !oom {
		t.Error("a kill after a restart should show")
	}

	// With the cursor hidden, c clears everything.
	m = send(m, key("esc"), key("c"))
	if _, oom := mark(m, "shop"); oom {
		t.Error("c without a cursor should clear all markers")
	}
}
