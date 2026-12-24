package ui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/table"
)

// procSnapshot is snapshot with processes of the container "solo".
func procSnapshot(cpuWeb, cpuJob float64) SnapshotMsg {
	s := snapshot(60, 30)
	s.ProcsFor = "solo"
	s.ProcsOK = true
	s.Procs = []sample.Process{
		{Pid: 100, NSPid: 1, State: 'S', Comm: "tini", Cmdline: "tini -- run", RSS: 1 << 20, HasRates: true},
		{Pid: 101, PPid: 100, NSPid: 7, State: 'R', Comm: "web", Cmdline: "web serve", RSS: 50 << 20, HasRates: true, CPUPercent: cpuWeb},
		{Pid: 102, PPid: 101, NSPid: 8, State: 'S', Comm: "job", Cmdline: "job queue", RSS: 20 << 20, HasRates: true, CPUPercent: cpuJob},
	}
	return s
}

// openProcs opens the process view of "solo" from the container table and
// records the SetFocus calls.
func openProcs(t *testing.T, width int) (Model, *[]string) {
	t.Helper()
	focus := &[]string{}
	deps := Deps{SetFocus: func(id string) { *focus = append(*focus, id) }}
	m := send(New(table.Options{Flat: true}, deps), tea.WindowSizeMsg{Width: width, Height: 12}, snapshot(60, 30))
	m = send(m, key("down"), key("down"), key("down"), key("enter"))
	if _, ok := m.top().(*procs); !ok {
		t.Fatalf("enter opened %T, want the process view", m.top())
	}
	return m, focus
}

func ps(m Model) *procs { return m.top().(*procs) }

func procNames(m Model) string {
	var out []string
	for _, r := range ps(m).rows {
		out = append(out, r.Prefix+r.P.Comm)
	}
	return strings.Join(out, ",")
}

func TestProcsOpenAndClose(t *testing.T) {
	m, focus := openProcs(t, 140)
	m = send(m, procSnapshot(30, 10), procSnapshot(30, 10))
	if want := []string{"solo"}; !slices.Equal(*focus, want) {
		t.Errorf("focus calls %q, want %q", *focus, want)
	}
	m = send(m, key("esc"))
	if want := []string{"solo", ""}; !slices.Equal(*focus, want) {
		t.Errorf("focus calls after esc %q, want %q", *focus, want)
	}
	if m.top() != m.bases[viewContainers] {
		t.Errorf("esc left %T in front", m.top())
	}
}

func TestProcsWithoutDeps(t *testing.T) {
	m := send(New(table.Options{Flat: true}, Deps{}), snapshot(60, 30), key("down"), key("enter"))
	if len(m.stack) != 1 {
		t.Fatalf("%d screens on the stack after enter, want 1", len(m.stack))
	}
	m = send(m, key("esc"))
	if len(m.stack) != 0 {
		t.Errorf("%d screens left on the stack", len(m.stack))
	}
}

func TestProcsView(t *testing.T) {
	m, _ := openProcs(t, 140)
	m = send(m, procSnapshot(30, 10))
	wantView(t, m,
		"dop  solo  processes   3 processes   CPU 1% of 2 cores   MEM 100M   sort: cpu↓",
		"PID", "COMMAND", "101", "30%", "50M", "web serve", "job queue", "tini -- run", "q back")
	if lines := strings.Count(m.View(), "\n") + 1; lines != 12 {
		t.Errorf("view has %d lines, want the full 12-line screen", lines)
	}
}

func TestProcsNotices(t *testing.T) {
	gone := procSnapshot(30, 10)
	gone.Entries = gone.Entries[:2]
	stopped := procSnapshot(30, 10)
	stopped.Entries[2].C.State = "exited"
	other := procSnapshot(30, 10)
	other.ProcsFor = "shop-a"
	unreadable := procSnapshot(30, 10)
	unreadable.Procs, unreadable.ProcsOK = nil, false

	for _, tt := range []struct {
		snap SnapshotMsg
		want string
	}{
		{gone, "container is gone"},
		{stopped, "container is not running"},
		{other, "loading…"},
		{unreadable, "process list is not available for this container (its cgroup could not be read)"},
	} {
		m, _ := openProcs(t, 140)
		m = send(m, procSnapshot(30, 10), tt.snap)
		view := stripANSI(m.View())
		if !strings.Contains(view, tt.want) || !strings.Contains(view, "dop  solo  processes   ") {
			t.Errorf("view lacks %q or the title:\n%s", tt.want, view)
		}
		if strings.Contains(view, "web serve") || strings.Contains(view, "3 processes") {
			t.Errorf("%s: view still shows processes:\n%s", tt.want, view)
		}
		if m = send(m, procSnapshot(30, 10)); procNames(m) != "tini,└ web,  └ job" {
			t.Errorf("%s: rows did not come back: %s", tt.want, procNames(m))
		}
	}
}

func TestProcsKeys(t *testing.T) {
	m, _ := openProcs(t, 140)
	m = send(m, procSnapshot(10, 30))
	for _, step := range []struct{ keys, rows, title string }{
		{"", "tini,└ web,  └ job", "sort: cpu↓"}, // the tree is the default
		{"t", "job,web,tini", "sort: cpu↓   flat"},
		{"r", "tini,web,job", "sort: cpu↑   flat"},
		{"r>", "web,job,tini", "sort: mem↓   flat"},
		{",<", "tini,web,job", "sort: pid↑   flat"},
		{"r", "job,web,tini", "sort: pid↓   flat"},
		{"r<", "job,tini,web", "sort: name↑   flat"},
		{"t", "tini,└ web,  └ job", "sort: name↑"},
		{"/WEB", "tini,└ web", "sort: name↑"},
	} {
		if step.keys != "" {
			m = send(m, key(step.keys))
		}
		if got := procNames(m); got != step.rows {
			t.Errorf("after %q: rows %q, want %q", step.keys, got, step.rows)
		}
		if got := ps(m).title(&m); !strings.HasSuffix(got, step.title) {
			t.Errorf("after %q: title %q, want suffix %q", step.keys, got, step.title)
		}
	}

	// The first esc clears the filter, the next one leaves.
	m = send(m, key("enter"), key("esc"))
	if got := procNames(m); got != "tini,└ web,  └ job" {
		t.Errorf("after clearing the filter: %q", got)
	}
	if m = send(m, key("esc")); len(m.stack) != 0 {
		t.Error("second esc should close the view")
	}
}

func TestProcsInspect(t *testing.T) {
	m, focus := openProcs(t, 140)
	m = send(m, key("i"))
	if len(m.stack) != 2 {
		t.Fatalf("%d screens on the stack, want 2", len(m.stack))
	}
	m = send(m, key("esc"))
	if _, ok := m.top().(*procs); !ok {
		t.Errorf("esc from the details left %T in front", m.top())
	}
	if want := []string{"solo"}; !slices.Equal(*focus, want) {
		t.Errorf("focus calls %q, want %q", *focus, want)
	}
}

func TestProcsCursorFollowsProcess(t *testing.T) {
	m, _ := openProcs(t, 140)
	m = send(m, key("t"), procSnapshot(30, 10), key("down"), key("down")) // flat; onto job
	m = send(m, procSnapshot(10, 30))                                     // job overtakes web
	if s := ps(m); s.list.cursor != 0 || s.list.key != "p:102" {
		t.Errorf("cursor at %d on %s, want 0 on p:102", s.list.cursor, s.list.key)
	}
}

func TestProcsQuit(t *testing.T) {
	m, _ := openProcs(t, 140)
	m = send(m, procSnapshot(30, 10))

	typing := send(m, key("/"))
	next, cmd := typing.Update(key("q"))
	if cmd != nil || ps(next.(Model)).filter.text != "q" {
		t.Errorf("q while typing: command %v, filter %q", cmd != nil, ps(next.(Model)).filter.text)
	}

	m = send(next.(Model), key("esc"), key("q"))
	if len(m.stack) != 0 {
		t.Errorf("q should go back to the container table: stack depth %d", len(m.stack))
	}
}

func TestProcsNarrowTerminalDoesNotOverflow(t *testing.T) {
	unreadable := procSnapshot(30, 10)
	unreadable.ProcsOK = false
	for _, width := range []int{20, 40, 60, 80} {
		m, _ := openProcs(t, width)
		for _, snap := range []SnapshotMsg{procSnapshot(30, 10), unreadable} {
			m = send(m, snap)
			wantWidth(t, "processes", m, width)
		}
	}
}

func TestProcsSortByReadAndWrite(t *testing.T) {
	snap := procSnapshot(0, 0)
	for i, io := range []struct{ read, write float64 }{{1, 20}, {3, 10}, {2, 30}} { // tini, web, job
		p := &snap.Procs[i]
		p.IOOK, p.ReadRate, p.WriteRate = true, io.read, io.write
		p.ReadBytes, p.WriteBytes = uint64(100-io.read), uint64(100-io.write)
	}
	m, _ := openProcs(t, 140)
	m = send(m, key("t"), snap, key(">"), key(">")) // flat; cpu, mem, read
	check := func(when, rows, header string) {
		t.Helper()
		if _, h := titleAndHeader(m); procNames(m) != rows || !strings.Contains(h, header) {
			t.Errorf("%s: rows %q, want %q; header %q, want %q", when, procNames(m), rows, h, header)
		}
	}
	check("cpu>>", "web,job,tini", "READ/s↓")
	m = send(m, key(">"))
	check("cpu>>>", "job,tini,web", "WRITE/s↓")
	m = send(m, key("<"))
	check("back", "web,job,tini", "READ/s↓")

	click := func(title string) { m = send(m, leftClick(columnEnd(t, m, title), 1)) }
	click("WRITE/s")
	check("click on WRITE/s", "job,tini,web", "WRITE/s↓")
	click("WRITE/s")
	check("second click on WRITE/s", "web,tini,job", "WRITE/s↑")
	click("READ/s")
	check("click on READ/s", "web,job,tini", "READ/s↓")
	m = send(m, key("a"), key("a")) // totals since start
	check("totals", "tini,job,web", "READ↓")
	click("WRITE")
	check("click on WRITE", "web,tini,job", "WRITE↓")
	click("READ")
	check("click on READ", "tini,job,web", "READ↓")
}

func TestProcsThreadsKey(t *testing.T) {
	var asked []bool
	deps := Deps{SetThreads: func(on bool) { asked = append(asked, on) }}
	m := send(New(table.Options{Flat: true}, deps), tea.WindowSizeMsg{Width: 140, Height: 12}, snapshot(60, 30))
	m = send(m, key("down"), key("down"), key("down"), key("enter"), key("T"))
	if !m.threads || len(asked) != 1 || !asked[0] {
		t.Fatalf("T: on %v, asked %v", m.threads, asked)
	}
	wantView(t, m, "   threads", "T threads")
	m = send(m, key("T"))
	if m.threads || len(asked) != 2 || asked[1] {
		t.Errorf("T again: on %v, asked %v", m.threads, asked)
	}
}

func TestProcsTitleLimits(t *testing.T) {
	title := func(mut func(m *sample.Metrics)) string {
		m, _ := openProcs(t, 160)
		snap := procSnapshot(30, 10)
		for i := range snap.Entries {
			if snap.Entries[i].C.ID == "solo" {
				mut(&snap.Entries[i].M)
			}
		}
		return strings.SplitN(send(m, snap).View(), "\n", 2)[0]
	}
	got := title(func(m *sample.Metrics) {
		m.CPUPercent, m.CPULimit = 150, 2
		m.MemUsage, m.MemLimit = 950<<20, 1<<30
		m.Pids, m.PidsLimit = 10, 100
	})
	for _, want := range []string{
		"CPU " + styled(table.Warn, "150% of 2 cores"),
		"MEM " + styled(table.Bad, "950M/1.0G"),
		"PIDS " + styled(table.Good, "10/100"),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("title lacks %q:\n%q", want, got)
		}
	}
	// Without limits: plain values, no PIDS.
	got = title(func(m *sample.Metrics) { m.CPULimit, m.MemLimit, m.PidsLimit = 0, 0, 0 })
	if plain := stripANSI(got); !strings.Contains(got, "   CPU 1%   MEM 100M   sort") || strings.Contains(plain, "PIDS") {
		t.Errorf("title without limits: %q", got)
	}
}
