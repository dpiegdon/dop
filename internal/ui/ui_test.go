package ui

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/table"
)

func snapshot(cpuA, cpuB float64) SnapshotMsg {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	mk := func(name, project, health string, cpu float64) table.Entry {
		c := &docker.Container{ID: name, Name: name, State: "running", Health: health, StartedAt: now.Add(-time.Hour)}
		if project != "" {
			c.Labels = map[string]string{docker.LabelProject: project, docker.LabelService: strings.TrimPrefix(name, project+"-")}
		}
		return table.Entry{C: c, M: sample.Metrics{OK: true, HasRates: true, CPUPercent: cpu, CPULimit: 2, MemUsage: 100 << 20}}
	}
	return SnapshotMsg{
		Time: now,
		Host: sample.Host{CPUs: 8, CPUPercent: 150, MemTotal: 16 << 30, MemUsed: 4 << 30},
		Entries: []table.Entry{
			mk("shop-a", "shop", "healthy", cpuA),
			mk("shop-b", "shop", "unhealthy", cpuB),
			mk("solo", "", "", 1),
		},
	}
}

func send(m Model, msgs ...tea.Msg) Model {
	for _, msg := range msgs {
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	return m
}

func key(s string) tea.Msg {
	switch s {
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "home":
		return tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "ctrl+u":
		return tea.KeyMsg{Type: tea.KeyCtrlU}
	case " ":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func cs(m Model) *containers { return m.bases[viewContainers].(*containers) }

func rowNames(m Model) string {
	var out []string
	for _, r := range cs(m).rows {
		out = append(out, r.Name)
	}
	return strings.Join(out, ",")
}

func press(m Model, keys ...string) Model {
	for _, k := range keys {
		m = send(m, key(k))
	}
	return m
}

func wantView(t *testing.T, m Model, want ...string) {
	t.Helper()
	view := stripANSI(m.View())
	for _, w := range want {
		if !strings.Contains(view, w) {
			t.Errorf("view lacks %q:\n%s", w, view)
		}
	}
}

func rejectView(t *testing.T, m Model, reject ...string) {
	t.Helper()
	view := stripANSI(m.View())
	for _, r := range reject {
		if strings.Contains(view, r) {
			t.Errorf("view should not have %q:\n%s", r, view)
		}
	}
}

// wantWidth checks that no line is wider than width cells.
func wantWidth(t *testing.T, what string, m Model, width int) {
	t.Helper()
	for i, line := range strings.Split(stripANSI(m.View()), "\n") {
		if n := runewidth.StringWidth(line); n > width {
			t.Errorf("%s: line %d is %d cells wide, want at most %d: %q", what, i, n, width, line)
		}
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == 0x1b:
			in = true
		case in && r == 'm':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestViewShowsTable(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))
	wantView(t, m,
		"3 containers (3 running)", "CPU 1.5 of 8 cores", "MEM 4.0G/16G",
		"NAME", "HEALTH", "shop", "2/2 up", "unhealthy", "up 1h", "60%", "100M", "(standalone)", "solo")
	if lines := strings.Count(m.View(), "\n") + 1; lines != 12 {
		t.Errorf("view has %d lines, want the full 12-line screen", lines)
	}
}

func TestCursorFollowsRowAcrossResort(t *testing.T) {
	m := send(New(table.Options{Sort: table.SortCPU}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))
	m = send(m, key("down"), key("down")) // onto shop-a, the busiest
	if got := cs(m).rows[cs(m).list.cursor].Name; got != "a" {
		t.Fatalf("cursor on %q, want a", got)
	}
	m = send(m, snapshot(10, 90)) // b overtakes a
	if got := cs(m).rows[cs(m).list.cursor].Name; got != "a" || cs(m).list.cursor != 2 {
		t.Errorf("cursor on %q at %d, want a at 2", got, cs(m).list.cursor)
	}
}

func TestKeys(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))

	m = send(m, key("down"), key("down"), key(" ")) // fold from a container row
	if got := rowNames(m); got != "shop,(standalone),solo" {
		t.Errorf("after fold: %s", got)
	}
	if cs(m).rows[cs(m).list.cursor].Name != "shop" {
		t.Errorf("cursor should land on the folded project, is on %q", cs(m).rows[cs(m).list.cursor].Name)
	}
	m = send(m, key(" "), key("t"))
	if got := rowNames(m); got != "shop-a,shop-b,solo" {
		t.Errorf("flat: %s", got)
	}
	m = send(m, key(">"), key("r")) // cpu, ascending
	if got := rowNames(m); got != "solo,shop-b,shop-a" {
		t.Errorf("sorted by cpu reversed: %s", got)
	}

	m = send(m, key("/"), key("s"), key("o"), key("l"))
	if !cs(m).filter.typing || rowNames(m) != "solo" {
		t.Errorf("while typing filter: filtering=%v rows=%s", cs(m).filter.typing, rowNames(m))
	}
	m = send(m, key("enter"))
	if cs(m).filter.typing || rowNames(m) != "solo" {
		t.Errorf("enter should keep the filter: filtering=%v rows=%s", cs(m).filter.typing, rowNames(m))
	}
	m = send(m, key("esc"))
	if cs(m).filter.text != "" || len(cs(m).rows) != 3 {
		t.Errorf("esc should clear the filter: %q %s", cs(m).filter.text, rowNames(m))
	}

	// While typing a filter, letters are text, not commands.
	m = send(m, key("/"), key("q"), key("t"))
	if cs(m).filter.text != "qt" || !cs(m).opts.Flat {
		t.Errorf("filter text %q, flat %v", cs(m).filter.text, cs(m).opts.Flat)
	}
}

func TestQuit(t *testing.T) {
	_, cmd := New(table.Options{}, Deps{}).Update(key("q"))
	if cmd == nil {
		t.Fatal("q should quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q should produce a quit message")
	}
}

func TestScrolling(t *testing.T) {
	// Height 5 leaves two table rows.
	m := send(New(table.Options{Flat: true}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 5}, snapshot(60, 30))
	m = send(m, key("down"), key("down"), key("down"))
	if cs(m).list.cursor != 2 || cs(m).list.offset != 1 {
		t.Errorf("cursor %d offset %d, want 2 and 1", cs(m).list.cursor, cs(m).list.offset)
	}
	if view := m.View(); strings.Contains(view, "shop-a") || !strings.Contains(view, "solo") {
		t.Errorf("first row should have scrolled out:\n%s", view)
	}
}

func TestNarrowTerminalDoesNotOverflow(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 60, Height: 10}, snapshot(60, 30))
	wantWidth(t, "containers", m, 60)
}

func TestCursorStaysOnTopUntilMoved(t *testing.T) {
	m := send(New(table.Options{Sort: table.SortCPU, Flat: true}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))
	m = send(m, snapshot(10, 90)) // shop-b takes the top
	if cs(m).list.cursor != 0 || cs(m).rows[0].Name != "shop-b" {
		t.Errorf("cursor %d, top row %q", cs(m).list.cursor, cs(m).rows[0].Name)
	}
}

func TestCoalescedKeys(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))
	m = send(m, key("jjj")) // three keys delivered as one message
	if cs(m).list.cursor != 2 {
		t.Errorf("cursor %d, want 2", cs(m).list.cursor)
	}
	m = send(m, key("/solo"))
	if !cs(m).filter.typing || cs(m).filter.text != "solo" {
		t.Errorf("filtering %v, filter %q", cs(m).filter.typing, cs(m).filter.text)
	}
}

func TestHistoryRecordedBehindOtherScreens(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30), key("2"))
	for i := 1; i <= 3; i++ {
		s := snapshot(60, 30)
		s.Time = s.Time.Add(time.Duration(i) * time.Second)
		m = send(m, s)
	}
	history := m.bases[viewContainers].(*containers).history
	if len(history) == 0 {
		t.Fatal("no history")
	}
	for id, h := range history {
		if len(h) != 4 {
			t.Errorf("%s: %d samples, want 4", id, len(h))
		}
	}
}

func TestTitleShortensTabsWhenNarrow(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))
	wantView(t, m, "[1 containers] 2 networks 3 volumes 4 images", "sort: name")
	m = send(m, tea.WindowSizeMsg{Width: 100, Height: 12})
	wantView(t, m, "[1 containers] 2 3 4 ", "sort: name")
	m = send(m, key("3"))
	wantView(t, m, "1 containers 2 networks [3 volumes] 4 images")
	m = send(m, tea.WindowSizeMsg{Width: 40, Height: 12})
	wantView(t, m, "1 2 [3 volumes] 4 ")
}

func TestPastedKeysAllApply(t *testing.T) {
	inspected := 0
	deps := Deps{InspectRaw: func(docker.Kind, string) ([]byte, error) { inspected++; return nil, nil }}
	m := send(New(table.Options{}, deps), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30), key("down"), key("down"), key("i"))
	// "I" returns a command; the "q" after it must still close the raw view.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Iq")})
	if cmd == nil {
		t.Fatal("no command for I")
	}
	if depth := len(next.(Model).stack); depth != 1 {
		t.Errorf("stack depth %d after Iq, want 1", depth)
	}
}

func TestLimitedNote(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the note names the user")
	}
	s := snapshot(60, 30)
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 160, Height: 12}, s)
	rejectView(t, m, "limited")
	s.Entries[0].M.NetDenied = true
	m = send(m, s)
	wantView(t, m, "limited data (not root)", "?")
	if !strings.Contains(m.View(), styled(table.Bad, "limited data (not root)")) {
		t.Error("the note should be red")
	}
	if title := strings.SplitN(stripANSI(m.View()), "\n", 2)[0]; !strings.HasSuffix(title, "  limited data (not root)") || runewidth.StringWidth(title) != 160 {
		t.Errorf("the note should end the title: %q", title)
	}
}

// totalsSnapshot is procSnapshot taken secs seconds later, with counters that
// grow by one second of CPU time and 1 KiB of traffic and I/O per second.
func totalsSnapshot(secs int) SnapshotMsg {
	s := procSnapshot(30, 10)
	s.Time = s.Time.Add(time.Duration(secs) * time.Second)
	n := uint64(100+secs) << 10
	for i := range s.Entries {
		m := &s.Entries[i].M
		m.CPUTime = time.Duration(100+secs) * time.Second
		m.NetOK, m.NetRxBytes, m.NetTxBytes, m.DiskReadBytes, m.DiskWriteBytes = true, n, n, n, n
	}
	for i := range s.Procs {
		p := &s.Procs[i]
		p.StartTime, p.CPUTimeOK, p.CPUTime = 1, true, time.Duration(100+secs)*time.Second
		p.IOOK, p.ReadBytes, p.WriteBytes = true, n, n
	}
	s.Networks = []*docker.Network{{ID: "f0f0f0f0f0f0aaaa", Name: "front", Driver: "bridge"}}
	s.IfRates = map[string]sample.IfRate{"br-f0f0f0f0f0f0": {Rx: 1, Tx: 2, RxBytes: n, TxBytes: n}}
	return s
}

func TestTotalsKey(t *testing.T) {
	m := send(New(table.Options{Flat: true}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, totalsSnapshot(0))
	wantView(t, m, "CPU%", "60%")
	rejectView(t, m, "totals since", "TIME")

	switched := totalsSnapshot(0).Time.Local().Format("15:04:05")
	m = send(m, key("a"), totalsSnapshot(5))
	if m.totals.Mode != table.SinceSwitch {
		t.Fatalf("mode %v after a", m.totals.Mode)
	}
	wantView(t, m, "totals since "+switched, "TIME", " 5.0s ", "5.0K/5.0K")
	rejectView(t, m, "CPU%")

	m = send(m, key("a"))
	wantView(t, m, "totals since start", "TIME", "1m45s", "105K/105K")

	m = send(m, key("a"))
	wantView(t, m, "CPU%", "60%")
	rejectView(t, m, "totals since", "TIME")

	// Entering the mode again takes a new baseline.
	m = send(m, key("a"))
	wantView(t, m, "totals since "+totalsSnapshot(5).Time.Local().Format("15:04:05"), " 0.0s ", "0/0")
	m = send(m, totalsSnapshot(7))
	wantView(t, m, " 2.0s ", "2.0K/2.0K")

	// Not while typing a filter.
	m = send(m, key("/"), key("a"))
	if m.totals.Mode != table.SinceSwitch || cs(m).filter.text != "a" {
		t.Errorf("a while filtering: mode %v, filter %q", m.totals.Mode, cs(m).filter.text)
	}
}

func TestTotalsKeyOnOtherScreens(t *testing.T) {
	m := send(New(table.Options{Flat: true}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, totalsSnapshot(0))
	m = send(m, key("down"), key("down"), key("down"), key("enter"), totalsSnapshot(0))
	if _, ok := m.top().(*procs); !ok {
		t.Fatalf("top is %T", m.top())
	}
	m = send(m, key("a"), key("a"))
	wantView(t, m, "totals since start", "TIME", "READ", "WRITE", "1m40s", "100K")
	rejectView(t, m, "CPU%", "READ/s")
	if cs(m).cols[3].Title != "TIME" {
		t.Errorf("container table below has %q", cs(m).cols[3].Title)
	}
	m = send(m, key("a"), key("2"))
	wantView(t, m, "TRAFFIC rx/tx", "1/2")
	m = send(m, key("a"), key("a"))
	wantView(t, m, "totals since start", "100K/100K")
	m.push(newDetail(docker.KindNetwork, "f0f0f0f0f0f0aaaa"))
	wantView(t, m, "rx 100K, tx 100K on br-f0f0f0f0f0f0")
	m = send(m, key("a"))
	wantView(t, m, "rx 1/s, tx 2/s on br-f0f0f0f0f0f0")
}

func TestSortByPressureColumn(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))
	s := m.top().(*containers)
	if !s.sortBy("PSI") || s.opts.Sort != table.SortPSI || s.arrow() != "↓" {
		t.Errorf("sorted by %s%s", s.opts.Sort, s.arrow())
	}
}

func TestTitleHostUsageColours(t *testing.T) {
	for _, tt := range []struct {
		cpu  float64 // percent of 8 cores
		used uint64  // GiB of 16
		want [2]table.Style
	}{
		{150, 4, [2]table.Style{table.Good, table.Good}},
		{600, 12, [2]table.Style{table.Warn, table.Warn}},
		{760, 15, [2]table.Style{table.Bad, table.Bad}},
	} {
		snap := snapshot(60, 30)
		snap.Host.CPUPercent, snap.Host.MemUsed = tt.cpu, tt.used<<30
		m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 12}, snap)
		title := strings.SplitN(m.View(), "\n", 2)[0]
		cpu := fmt.Sprintf("%.1f of 8 cores", tt.cpu/100)
		mem := fmt.Sprintf("%.0fG/16G", float64(tt.used))
		if tt.used < 10 {
			mem = fmt.Sprintf("%.1fG/16G", float64(tt.used))
		}
		if !strings.Contains(title, styled(tt.want[0], cpu)) || !strings.Contains(title, styled(tt.want[1], mem)) {
			t.Errorf("cpu %v, mem %v: title %q", tt.cpu, tt.used, title)
		}
	}
}
