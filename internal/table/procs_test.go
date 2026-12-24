package table

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/sample"
)

func procPids(rows []ProcRow) []int {
	var out []int
	for _, r := range rows {
		out = append(out, r.P.Pid)
	}
	return out
}

// procDrawing returns the rows as "<prefix><command>".
func procDrawing(rows []ProcRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Prefix+r.P.Cmdline)
	}
	return out
}

func TestProcSortCycle(t *testing.T) {
	var names []string
	k := ProcCPU
	for range numProcSorts {
		names = append(names, k.String())
		if k.Next().Prev() != k {
			t.Errorf("Prev does not undo Next at %s", k)
		}
		k = k.Next()
	}
	if got := strings.Join(names, " "); got != "cpu mem read write name pid" || k != ProcCPU {
		t.Errorf("cycle %q ending at %s", got, k)
	}
}

// The sort keys of every table cycle in the order of its columns.
func TestSortKeysFollowColumns(t *testing.T) {
	check := func(table string, cols []Col, titles []string) {
		t.Helper()
		last := -1
		for _, title := range titles {
			i := slices.IndexFunc(cols, func(c Col) bool { return c.Title == title })
			if i <= last {
				t.Errorf("%s: key of column %s comes after the key of column %d", table, title, last)
			}
			last = i
		}
	}
	var titles []string
	for k := ProcPID; len(titles) < int(numProcSorts); k = k.Next() {
		titles = append(titles, k.Title(Rates))
	}
	check("processes", ProcCols(), titles)

	titles = nil
	for k := SortName; len(titles) < int(numSortKeys); k = k.Next() {
		titles = append(titles, k.Title(Rates))
	}
	check("containers", ContainerCols(), titles)

	for name, tt := range map[string]struct {
		keys []ResourceKey
		cols []Col
	}{
		"networks": {NetworkKeys(), NetworkCols()},
		"volumes":  {VolumeKeys(), VolumeCols()},
		"images":   {ImageKeys(), ImageCols()},
	} {
		titles = nil
		for _, k := range tt.keys {
			titles = append(titles, k.Title)
		}
		check(name, tt.cols, titles)
	}
}

func TestBuildProcsSort(t *testing.T) {
	procs := []sample.Process{
		{Pid: 4, Cmdline: "beta", CPUPercent: 5, RSS: 10, ReadRate: 1, WriteRate: 1},
		{Pid: 3, Comm: "alpha", CPUPercent: 5, RSS: 30, ReadRate: 3},
		{Pid: 1, Cmdline: "gamma", CPUPercent: 9, RSS: 20, WriteRate: 7},
		{Pid: 2, Cmdline: "beta", CPUPercent: 1, RSS: 20, WriteRate: 2},
	}
	tests := []struct {
		sort    ProcSort
		reverse bool
		want    []int
	}{
		{ProcCPU, false, []int{1, 3, 4, 2}},
		{ProcCPU, true, []int{2, 3, 4, 1}},
		{ProcMem, false, []int{3, 1, 2, 4}},
		{ProcMem, true, []int{4, 1, 2, 3}},
		{ProcPID, false, []int{1, 2, 3, 4}},
		{ProcPID, true, []int{4, 3, 2, 1}},
		{ProcRead, false, []int{3, 4, 1, 2}},
		{ProcRead, true, []int{1, 2, 4, 3}},
		{ProcWrite, false, []int{1, 2, 4, 3}},
		{ProcWrite, true, []int{3, 4, 2, 1}},
		{ProcName, false, []int{3, 2, 4, 1}},
		{ProcName, true, []int{1, 2, 4, 3}},
	}
	for _, tt := range tests {
		rows := BuildProcs(procs, ProcOptions{Sort: tt.sort, Reverse: tt.reverse})
		if got := procPids(rows); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s reverse=%v: got %v, want %v", tt.sort, tt.reverse, got, tt.want)
		}
		if rows[0].Key != "p:"+rows[0].Grid()[0].plain() || rows[0].Prefix != "" {
			t.Errorf("flat row: %+v", rows[0])
		}
	}
}

func TestBuildProcsFilter(t *testing.T) {
	procs := []sample.Process{
		{Pid: 1, Comm: "init", Cmdline: "/sbin/tini"},
		{Pid: 12, PPid: 1, Cmdline: "Nginx master"},
		{Pid: 13, PPid: 12, Cmdline: "worker"},
		{Pid: 14, PPid: 12, Comm: "Zed"},
		{Pid: 15, PPid: 1, Cmdline: "sleep 12000"},
	}
	tests := []struct {
		filter     string
		flat, tree []int
	}{
		{"", []int{1, 12, 13, 14, 15}, []int{1, 12, 13, 14, 15}},
		{"NGINX", []int{12}, []int{1, 12}},
		{"zed", []int{14}, []int{1, 12, 14}},
		{"init", nil, nil}, // Comm does not count when there is a Cmdline
		{"13", []int{13}, []int{1, 12, 13}},
		{"1", []int{1, 15}, []int{1, 15}}, // a whole PID, or part of a command
		{"nothing", nil, nil},
	}
	for _, tt := range tests {
		for _, tree := range []bool{false, true} {
			want := tt.flat
			if tree {
				want = tt.tree
			}
			got := procPids(BuildProcs(procs, ProcOptions{Sort: ProcPID, Filter: tt.filter, Tree: tree}))
			if !reflect.DeepEqual(got, want) {
				t.Errorf("filter %q tree=%v: got %v, want %v", tt.filter, tree, got, want)
			}
		}
	}

	// Hidden siblings do not count for the drawing.
	got := procDrawing(BuildProcs(procs, ProcOptions{Sort: ProcPID, Filter: "worker", Tree: true}))
	if want := []string{"/sbin/tini", "└ Nginx master", "  └ worker"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestBuildProcsTree(t *testing.T) {
	procs := []sample.Process{
		{Pid: 9, PPid: 500, Cmdline: "orphan"},
		{Pid: 10, PPid: 9, Cmdline: "orphan-child"},
		{Pid: 1, PPid: 400, Cmdline: "root"},
		{Pid: 2, PPid: 1, Cmdline: "a", CPUPercent: 1},
		{Pid: 3, PPid: 1, Cmdline: "b", CPUPercent: 2},
		{Pid: 4, PPid: 2, Cmdline: "a1"},
		{Pid: 5, PPid: 2, Cmdline: "a2", CPUPercent: 3},
		{Pid: 6, PPid: 3, Cmdline: "b1"},
	}
	got := procDrawing(BuildProcs(procs, ProcOptions{Sort: ProcPID, Tree: true}))
	want := []string{
		"root",
		"├ a",
		"│ ├ a1",
		"│ └ a2",
		"└ b",
		"  └ b1",
		"orphan",
		"└ orphan-child",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("by pid:\ngot  %q\nwant %q", got, want)
	}

	got = procDrawing(BuildProcs(procs, ProcOptions{Sort: ProcCPU, Tree: true}))
	want = []string{
		"root",
		"├ b",
		"│ └ b1",
		"└ a",
		"  ├ a2",
		"  └ a1",
		"orphan",
		"└ orphan-child",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("by cpu:\ngot  %q\nwant %q", got, want)
	}
}

func TestBuildProcsTreeDeep(t *testing.T) {
	const n = 20000
	procs := make([]sample.Process, n)
	for i := range procs {
		procs[i] = sample.Process{Pid: i + 1, PPid: i, Cmdline: "p"}
	}
	start := time.Now()
	rows := BuildProcs(procs, ProcOptions{Sort: ProcPID, Tree: true})
	if len(rows) != n {
		t.Fatalf("%d rows, want %d", len(rows), n)
	}
	if w := len([]rune(rows[n-1].Prefix)); w > 2*maxTreeDepth {
		t.Errorf("deepest prefix is %d cells wide, want at most %d", w, 2*maxTreeDepth)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("a chain of %d processes took %v", n, d)
	}
}

func TestBuildProcsTreeCycles(t *testing.T) {
	procs := []sample.Process{
		{Pid: 1, PPid: 1, Cmdline: "self"},
		{Pid: 2, PPid: 5, Cmdline: "tail"}, // hangs off the cycle
		{Pid: 3, PPid: 5, Cmdline: "x"},
		{Pid: 4, PPid: 3, Cmdline: "y"},
		{Pid: 5, PPid: 4, Cmdline: "z"},
	}
	got := procDrawing(BuildProcs(procs, ProcOptions{Sort: ProcPID, Tree: true}))
	want := []string{"self", "x", "└ y", "  └ z", "    └ tail"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	got = procDrawing(BuildProcs(procs, ProcOptions{Sort: ProcPID, Tree: true, Filter: "y"}))
	if want := []string{"x", "└ y"}; !reflect.DeepEqual(got, want) {
		t.Errorf("filtered: got %q, want %q", got, want)
	}
}

func TestProcGrid(t *testing.T) {
	normal := sample.Process{
		Pid: 4242, NSPid: 7, UID: 0, State: 'R', Comm: "web", Cmdline: "web --port 80", Threads: 3, RSS: 5 << 20,
		HasRates: true, CPUPercent: 12.4, IOOK: true, ReadRate: 2048, WriteRate: 0,
	}
	with := func(change func(p *sample.Process)) sample.Process {
		p := normal
		change(&p)
		return p
	}
	tests := []struct {
		name   string
		p      sample.Process
		prefix string
		want   string // cells joined by "|"
		state  Style
		cmd    Style
	}{
		{"normal", normal, "", "4242|7|0|R|12%|5.0M|3|2.0K|0|web --port 80", Good, Plain},
		{"in tree", normal, "│ └ ", "4242|7|0|R|12%|5.0M|3|2.0K|0|│ └ web --port 80", Good, Plain},
		{"first seen", with(func(p *sample.Process) { p.HasRates = false; p.State = 'S' }), "",
			"4242|7|0|S||5.0M|3|||web --port 80", Plain, Plain},
		{"no io", with(func(p *sample.Process) { p.IOOK = false; p.State = 'D' }), "",
			"4242|7|0|D|12%|5.0M|3|||web --port 80", Warn, Plain},
		{"zombie", with(func(p *sample.Process) { p.Cmdline = ""; p.Comm = "we\x1bb"; p.State = 'Z'; p.RSS = 0 }), "└ ",
			"4242|7|0|Z|12%|0|3|2.0K|0|└ [we?b]", Bad, Dim},
		{"unknown ids", with(func(p *sample.Process) { p.NSPid = 0; p.UID = -1; p.State = 'T' }), "",
			"4242|||T|12%|5.0M|3|2.0K|0|web --port 80", Warn, Plain},
		{"user name", with(func(p *sample.Process) { p.User = "ro\x1bot" }), "",
			"4242|7|ro?ot|R|12%|5.0M|3|2.0K|0|web --port 80", Good, Plain},
		{"escape sequence", with(func(p *sample.Process) { p.Cmdline = "a\x1b[31mb\nc"; p.State = 't' }), "",
			"4242|7|0|t|12%|5.0M|3|2.0K|0|a?[31mb?c", Warn, Plain},
	}
	for _, tt := range tests {
		r := ProcRow{P: &tt.p, Prefix: tt.prefix}
		cells := r.Grid()
		var texts []string
		for _, c := range cells {
			texts = append(texts, c.plain())
		}
		if got := strings.Join(texts, "|"); got != tt.want {
			t.Errorf("%s:\ngot  %q\nwant %q", tt.name, got, tt.want)
		}
		if got := cells[3][0].Style; got != tt.state {
			t.Errorf("%s: state style %v, want %v", tt.name, got, tt.state)
		}
		command := cells[len(cells)-1]
		if got := command[len(command)-1].Style; got != tt.cmd {
			t.Errorf("%s: command style %v, want %v", tt.name, got, tt.cmd)
		}
	}
}

func TestProcColsFit(t *testing.T) {
	r := ProcRow{P: &sample.Process{
		Pid: 4194304, NSPid: 32768, UID: 100000, User: "systemd-network", State: 'S', Cmdline: strings.Repeat("long ", 50), Threads: 1234, RSS: 500 << 20,
		HasRates: true, CPUPercent: 1600, IOOK: true, ReadRate: 900 << 20, WriteRate: 900 << 20,
	}}
	for _, tt := range []struct{ width, columns int }{{140, 10}, {80, 10}, {60, 7}, {45, 5}} {
		cols := Fit(ProcCols(), tt.width)
		shown := 0
		for _, c := range cols {
			if c.Width > 0 {
				shown++
			}
		}
		if shown != tt.columns {
			t.Errorf("width %d: %d columns shown, want %d", tt.width, shown, tt.columns)
		}
		for _, line := range []string{HeaderLine(cols), Line(cols, r.Grid(), Plain, nil)} {
			if got := runewidth.StringWidth(line); got != tt.width {
				t.Errorf("width %d: line is %d cells wide: %q", tt.width, got, line)
			}
		}
	}
}

func TestBuildProcsThreads(t *testing.T) {
	procs := []sample.Process{
		{Pid: 1, Cmdline: "init", Threads: 1},
		{Pid: 2, PPid: 1, Cmdline: "server", Threads: 3, Tasks: []sample.Process{
			{Pid: 2, PPid: 2, Thread: true, Comm: "server", CPUPercent: 1, HasRates: true},
			{Pid: 7, PPid: 2, Thread: true, Comm: "io", CPUPercent: 9, HasRates: true},
			{Pid: 8, PPid: 2, Thread: true, Comm: "gc", CPUPercent: 5, HasRates: true},
		}},
		{Pid: 3, PPid: 2, Cmdline: "child", Threads: 1},
	}
	draw := func(o ProcOptions) string {
		var out []string
		for _, r := range BuildProcs(procs, o) {
			name := r.P.Cmdline
			if r.P.Thread {
				name = "{" + r.P.Comm + "}"
			}
			out = append(out, r.Prefix+name)
		}
		return strings.Join(out, " | ")
	}
	for name, tt := range map[string]struct {
		opts ProcOptions
		want string
	}{
		"off":          {ProcOptions{Sort: ProcPID}, "init | server | child"},
		"flat by pid":  {ProcOptions{Sort: ProcPID, Threads: true}, "init | server | ├ {server} | ├ {io} | └ {gc} | child"},
		"flat by cpu":  {ProcOptions{Sort: ProcCPU, Threads: true}, "init | server | ├ {io} | ├ {gc} | └ {server} | child"},
		"tree":         {ProcOptions{Sort: ProcPID, Threads: true, Tree: true}, "init | └ server |   ├ {server} |   ├ {io} |   ├ {gc} |   └ child"},
		"thread match": {ProcOptions{Sort: ProcPID, Threads: true, Filter: "gc"}, "server | └ {gc}"},
		"proc match":   {ProcOptions{Sort: ProcPID, Threads: true, Filter: "serv"}, "server | ├ {server} | ├ {io} | └ {gc}"},
		"tree match":   {ProcOptions{Sort: ProcPID, Threads: true, Tree: true, Filter: "io"}, "init | └ server |   └ {io}"},
	} {
		if got := draw(tt.opts); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, tt.want)
		}
	}
	rows := BuildProcs(procs, ProcOptions{Sort: ProcPID, Threads: true})
	if rows[1].Key != "p:2" || rows[2].Key != "t:2" {
		t.Errorf("keys %q, %q", rows[1].Key, rows[2].Key)
	}
	cells := rows[3].Grid()
	if got := cells[0][0].Text + "|" + cells[4][0].Text + "|" + cells[5][0].Text + "|" + cells[6][0].Text; got != "7|9%||" {
		t.Errorf("thread cells: %q", got)
	}
}
