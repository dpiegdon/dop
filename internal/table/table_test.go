package table

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
)

func ct(name, project, service, number, state, health string) *docker.Container {
	c := &docker.Container{ID: "id-" + name, Name: name, State: state, Health: health, Image: "img/" + name}
	if project != "" {
		c.Labels = map[string]string{docker.LabelProject: project, docker.LabelService: service, docker.LabelNumber: number}
	}
	return c
}

func usage(cpu float64, mem uint64) sample.Metrics {
	return sample.Metrics{OK: true, HasRates: true, CPUPercent: cpu, MemUsage: mem, Pids: 1}
}

func testSnapshot() Snapshot {
	return Snapshot{Entries: []Entry{
		{ct("registry", "", "", "", "running", ""), usage(1, 50)},
		{ct("shop-web-1", "shop", "web", "1", "running", "healthy"), usage(60, 400)},
		{ct("shop-web-2", "shop", "web", "2", "running", "unhealthy"), usage(40, 300)},
		{ct("shop-db-1", "shop", "db", "1", "running", "healthy"), usage(20, 1200)},
		{ct("mon-grafana-1", "mon", "grafana", "1", "running", ""), usage(5, 100)},
		{ct("mon-job-1", "mon", "job", "1", "exited", ""), sample.Metrics{}},
	}}
}

func names(rows []Row) string {
	var out []string
	for i := range rows {
		out = append(out, strings.TrimSpace(Format(&rows[i], time.Time{}).Name))
	}
	return strings.Join(out, " | ")
}

func TestBuild(t *testing.T) {
	tests := []struct {
		name string
		opts Options
		want string
	}{
		{"by name, standalone last", Options{},
			"▼ mon | ├ grafana | └ job | ▼ shop | ├ db | └ ▼ web ×2 | ├ web-1 | └ web-2 | ▼ (standalone) | └ registry"},
		{"by cpu, groups by their sum", Options{Sort: SortCPU},
			"▼ shop | ├ ▼ web ×2 | │   ├ web-1 | │   └ web-2 | └ db | ▼ mon | ├ grafana | └ job | ▼ (standalone) | └ registry"},
		{"by mem reversed", Options{Sort: SortMem, Reverse: true},
			"▼ mon | ├ job | └ grafana | ▼ shop | ├ ▼ web ×2 | │   ├ web-2 | │   └ web-1 | └ db | ▼ (standalone) | └ registry"},
		{"collapsed", Options{Collapsed: map[string]bool{"shop": true}},
			"▼ mon | ├ grafana | └ job | ▶ shop | ▼ (standalone) | └ registry"},
		{"service collapsed", Options{Collapsed: map[string]bool{ServiceKey("shop", "web"): true}},
			"▼ mon | ├ grafana | └ job | ▼ shop | ├ db | └ ▶ web ×2 | ▼ (standalone) | └ registry"},
		{"running only", Options{RunningOnly: true},
			"▼ mon | └ grafana | ▼ shop | ├ db | └ ▼ web ×2 | ├ web-1 | └ web-2 | ▼ (standalone) | └ registry"},
		{"filter by container", Options{Filter: "WEB"},
			"▼ shop | └ ▼ web ×2 | ├ web-1 | └ web-2"},
		{"one replica left visible keeps its number", Options{Filter: "web-2"},
			"▼ shop | └ web-2"},
		{"filter by project", Options{Filter: "mon"},
			"▼ mon | ├ grafana | └ job"},
		{"filter by image", Options{Filter: "img/reg"},
			"▼ (standalone) | └ registry"},
		{"flat uses container names", Options{Flat: true, Sort: SortCPU},
			"shop-web-1 | shop-web-2 | shop-db-1 | mon-grafana-1 | registry | mon-job-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := names(Build(testSnapshot(), tt.opts)); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestGroupRow(t *testing.T) {
	rows := Build(testSnapshot(), Options{RunningOnly: true, Filter: "web"})
	g := rows[0]
	if g.Kind != RowGroup || g.Name != "shop" {
		t.Fatalf("unexpected first row %+v", g)
	}
	// Counts and health describe the whole project, sums only what is shown.
	if g.Running != 3 || g.Total != 3 || g.Health != "unhealthy" {
		t.Errorf("counts/health: %d/%d %q", g.Running, g.Total, g.Health)
	}
	if g.Metrics.CPUPercent != 100 || g.Metrics.MemUsage != 700 || g.Metrics.Pids != 2 {
		t.Errorf("sums: %+v", g.Metrics)
	}
	mon := Build(testSnapshot(), Options{Filter: "mon"})[0]
	if mon.Running != 1 || mon.Total != 2 || mon.Health != "" {
		t.Errorf("mon: %d/%d %q", mon.Running, mon.Total, mon.Health)
	}
}

func TestFormat(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	c := ct("shop-worker-1", "shop", "worker", "1", "running", "healthy")
	c.StartedAt = now.Add(-3 * 24 * time.Hour)
	c.RestartCount = 4
	r := Row{Kind: RowContainer, Name: "worker", Depth: 1, Container: c, Metrics: sample.Metrics{
		OK: true, HasRates: true, CPUPercent: 50, CPULimit: 0.5, Throttled: 7,
		MemUsage: 768 << 20, MemLimit: 1 << 30, OOMKills: 2, Pids: 12, PidsLimit: 100,
		NetOK: true, NetRx: 600 << 10, NetTx: 1500, DiskWrite: 4 << 20,
	}}
	got := Format(&r, now)
	want := Cells{
		Name: "  ├ worker", State: "up 3d ↻4", Health: "healthy",
		CPU: "50%", CPULimit: "0.5", Mem: "768M", MemLimit: "1.0G",
		Net: "600K/1.5K", Disk: "0/4.0M", Pids: "12/100",
		CPUFrac: 1, MemFrac: 0.75, Throttled: true, OOM: true,
	}
	if got != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	cpuFlag, memFlag := got.flags()
	if s := limitText(got.CPUFrac, got.CPULimit, cpuFlag); s != "100% of 0.5 T" {
		t.Errorf("cpu limit text %q", s)
	}
	if s := limitText(got.MemFrac, got.MemLimit, memFlag); s != "75% of 1.0G !" {
		t.Errorf("mem limit text %q", s)
	}

	// First sample: no rates yet, absolute values only.
	r.Metrics.HasRates = false
	if got := Format(&r, now); got.CPU != "" || got.Net != "" || got.Mem != "768M" || got.CPUFrac != -1 {
		t.Errorf("first sample: %+v", got)
	}

	// Host network: traffic is not the container's own.
	c.NetworkMode = "host"
	r.Metrics.HasRates, r.Metrics.NetOK = true, false
	if got := Format(&r, now); got.Net != "host" {
		t.Errorf("host network: %q", got.Net)
	}

	stopped := ct("job", "", "", "", "exited", "")
	stopped.ExitCode = 137
	got = Format(&Row{Kind: RowContainer, Name: "job", Container: stopped}, now)
	if got.State != "exited (137)" || !got.Dim || got.CPU != "" || got.Mem != "" {
		t.Errorf("stopped: %+v", got)
	}
}

func TestBytes(t *testing.T) {
	for v, want := range map[float64]string{
		0: "0", 999: "999", 1000: "1.0K", 1536: "1.5K", 10 << 10: "10K",
		999 << 10: "999K", 1 << 20: "1.0M", 1023 << 20: "1.0G", 1.5 * (1 << 30): "1.5G", 31 << 30: "31G",
	} {
		if got := Bytes(v); got != want {
			t.Errorf("Bytes(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second: "0s", 42 * time.Second: "42s", 17 * time.Minute: "17m",
		5 * time.Hour: "5h", 47 * time.Hour: "47h", 12 * 24 * time.Hour: "12d",
	} {
		if got := Duration(d); got != want {
			t.Errorf("Duration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestServiceRow(t *testing.T) {
	rows := Build(testSnapshot(), Options{Sort: SortCPU})
	svc, leaf := rows[1], rows[2]
	if svc.Kind != RowGroup || svc.Name != "web ×2" || svc.Depth != 1 || svc.Group != ServiceKey("shop", "web") {
		t.Fatalf("unexpected service row %+v", svc)
	}
	if svc.Running != 2 || svc.Total != 2 || svc.Health != "unhealthy" || svc.Metrics.CPUPercent != 100 {
		t.Errorf("service aggregates: %+v", svc)
	}
	// Folding at a replica folds its service, not the whole project.
	if leaf.Depth != 2 || leaf.Group != svc.Group {
		t.Errorf("replica row: %+v", leaf)
	}
	if db := rows[4]; db.Group != "shop" || db.Depth != 1 {
		t.Errorf("db row: %+v", db)
	}
}

func TestFit(t *testing.T) {
	cols := ContainerCols()
	width := func(cols []Col) int { return len([]rune(HeaderLine(cols))) }
	for _, total := range []int{30, 46, 60, 80, 100, 117, 126, 200} {
		fitted := Fit(cols, total)
		if got := width(fitted); got > total || (total >= 46 && got != total) {
			t.Errorf("width %d: header is %d cells", total, got)
		}
	}
	titles := func(total int) string {
		var out []string
		for _, c := range Fit(cols, total) {
			if c.Width > 0 {
				out = append(out, c.Title)
			}
		}
		return strings.Join(out, ",")
	}
	if got := titles(80); got != "NAME,STATE,HEALTH,CPU%,CPU/LIMIT,MEM" {
		t.Errorf("80 columns show %s", got)
	}
	if got := titles(46); got != "NAME,STATE,CPU%,MEM" {
		t.Errorf("46 columns show %s", got)
	}
	// HISTORY goes first, then PSI, then DISK r/w.
	all := "NAME,STATE,HEALTH,CPU%,CPU/LIMIT,HISTORY,MEM,MEM/LIMIT,NET rx/tx,DISK r/w,PSI,PIDS,PUB"
	noHistory := strings.Replace(all, "HISTORY,", "", 1)
	noPSI := strings.Replace(noHistory, "PSI,", "", 1)
	noDisk := strings.Replace(noPSI, "DISK r/w,", "", 1)
	for total, want := range map[int]string{
		131: all, 130: noHistory, 126: noHistory, 122: noHistory, 121: noPSI, 117: noPSI, 116: noDisk,
	} {
		if got := titles(total); got != want {
			t.Errorf("%d columns show %s, want %s", total, got, want)
		}
	}
}

func TestLine(t *testing.T) {
	cols := []Col{{Title: "A", Width: 4, Flex: true}, {Title: "B", Width: 5, Right: true}, {Title: "C", Width: 3}}
	cols = Fit(cols, 16)
	mark := func(st Style, s string) string { return fmt.Sprintf("<%d:%s>", st, s) }
	cells := []Cell{Text("name"), {{"12", Good}, {"%", Plain}}, Styled("toolong", Bad)}
	if got := Line(cols, cells, Plain, nil); got != "name     12% to…" {
		t.Errorf("plain: %q", got)
	}
	if got := Line(cols, cells, Dim, mark); got != "<1:name>     <3:12><1:%> <5:to…>" {
		t.Errorf("styled: %q", got)
	}
}

func TestCleanAndSparkline(t *testing.T) {
	if got := Clean("ok \x1b[31mred\nline\xff"); got != "ok ?[31mred?line?" {
		t.Errorf("Clean: %q", got)
	}
	if got := sparkline([]float64{0, 50, 100, 25}, 10); got != "▁▅█▃" {
		t.Errorf("Sparkline: %q", got)
	}
	if got := sparkline([]float64{1, 2}, 10); got != "▂▂" {
		t.Errorf("Sparkline below floor: %q", got)
	}
}

func TestPad(t *testing.T) {
	if got := Pad("a-very-long-container-name", 10, false); got != "a-very-lo…" {
		t.Errorf("truncate: %q", got)
	}
	if got := Pad("42", 5, true); got != "   42" {
		t.Errorf("right align: %q", got)
	}
}

func TestContainerNamesAreCleaned(t *testing.T) {
	c := &docker.Container{ID: "a", Name: "x\x1b[2J", State: "running", Labels: map[string]string{
		docker.LabelProject: "evil\x1b[31m", docker.LabelService: "svc\x07",
	}}
	rows := Build(Snapshot{Entries: []Entry{{C: c}}}, Options{})
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	for i := range rows {
		cells := Format(&rows[i], time.Time{})
		for _, cell := range cells.Grid(false, nil) {
			for _, span := range cell {
				if strings.ContainsAny(span.Text, "\x1b\x07") {
					t.Errorf("control characters reach the output: %q", span.Text)
				}
			}
		}
	}
}

func TestPublishedColumn(t *testing.T) {
	port := func(host int, ip string) docker.Port {
		return docker.Port{ContainerPort: 80, Proto: "tcp", HostIP: ip, HostPort: host}
	}
	mk := func(name string, ports ...docker.Port) Entry {
		return Entry{C: &docker.Container{ID: name, Name: name, State: "running", Ports: ports,
			Labels: map[string]string{docker.LabelProject: "p", docker.LabelService: name}}}
	}
	rows := Build(Snapshot{Entries: []Entry{
		mk("a", port(80, "0.0.0.0"), port(443, "0.0.0.0")), mk("b", port(81, "0.0.0.0")), mk("c", port(82, "127.0.0.1")),
	}}, Options{})
	got := map[string]string{}
	for i := range rows {
		cells := Format(&rows[i], time.Time{})
		got[rows[i].Name] = cells.Published
	}
	want := map[string]string{"p": "3", "a": "2", "b": "1", "c": ""}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: published %q, want %q (all: %v)", name, got[name], w, got)
		}
	}
}

func TestDeniedValues(t *testing.T) {
	mk := func(name string, m sample.Metrics) Entry {
		m.OK, m.HasRates = true, true
		return Entry{M: m, C: &docker.Container{ID: name, Name: name, State: "running",
			Labels: map[string]string{docker.LabelProject: "p", docker.LabelService: name}}}
	}
	snap := Snapshot{Entries: []Entry{
		mk("a", sample.Metrics{NetOK: true, NetRx: 1024}),
		mk("b", sample.Metrics{NetDenied: true}),
	}}
	if !snap.Denied() {
		t.Error("the snapshot has a denied value")
	}
	got := map[string]string{}
	rows := Build(snap, Options{})
	for i := range rows {
		cells := Format(&rows[i], time.Time{})
		got[rows[i].Name] = cells.Net
	}
	for name, want := range map[string]string{"p": "≥1.0K/0", "a": "1.0K/0", "b": "?"} {
		if got[name] != want {
			t.Errorf("%s: net %q, want %q", name, got[name], want)
		}
	}

	procs := Snapshot{ProcsOK: true, Procs: []sample.Process{{Pid: 1, UID: 999, HasRates: true, IODenied: true, UserDenied: true}}}
	if !procs.Denied() || (&Snapshot{}).Denied() {
		t.Error("Denied must follow the process flags")
	}
	row := BuildProcs(procs.Procs, ProcOptions{})[0]
	cells := row.Grid()
	if text := func(c Cell) string { return c[0].Text }; text(cells[2]) != "999?" || text(cells[7]) != "?" || text(cells[8]) != "?" {
		t.Errorf("process cells: %v", cells)
	}
}

func TestPressureColumn(t *testing.T) {
	mk := func(name, project string, cpu, mem, io float64) Entry {
		m := usage(1, 1)
		m.PSI.CPU.Some = sample.Stall{OK: true, Avg10: cpu, Avg60: 99}
		m.PSI.Memory.Some = sample.Stall{OK: true, Avg10: mem}
		m.PSI.IO.Some = sample.Stall{OK: true, Avg10: io}
		m.PSI.IO.Full = sample.Stall{OK: true, Avg10: 100}
		return Entry{ct(name, project, name, "1", "running", ""), m}
	}
	snap := Snapshot{Entries: []Entry{
		mk("idle", "p", 0, 0.4, 0),
		mk("low", "p", 9.4, 0, 1),
		mk("warn", "p", 1, 9.6, 0),
		mk("bad", "q", 0, 3, 40),
		mk("full", "q", 100, 0, 0),
		{ct("unknown", "q", "unknown", "1", "running", ""), usage(1, 1)},
	}}
	col := slices.IndexFunc(ContainerCols(), func(c Col) bool { return c.Title == "PSI" })
	for _, mode := range []Mode{Rates, SinceStart} {
		got := map[string]Span{}
		rows := Build(snap, Options{Totals: Totals{Mode: mode}})
		for i := range rows {
			cells := Format(&rows[i], time.Time{})
			got[rows[i].Name] = cells.Grid(true, nil)[col][0]
		}
		for name, want := range map[string]Span{
			"idle": {"0%", Dim}, "low": {"9%", Plain}, "warn": {"10%", Warn}, "bad": {"40%", Bad}, "full": {"100%", Bad}, "unknown": {},
			"p": {"10%", Warn}, "q": {"100%", Bad},
		} {
			if got[name] != want {
				t.Errorf("mode %d: %s shows %v, want %v", mode, name, got[name], want)
			}
		}
	}

	key, ok := ParseSortKey("psi")
	if !ok || key.Title(Rates) != "PSI" {
		t.Fatalf("sort key psi: %v %v", key, ok)
	}
	if got := names(Build(snap, Options{Sort: key, Flat: true})); got != "full | bad | warn | low | idle | unknown" {
		t.Errorf("by psi: %s", got)
	}
	if got := names(Build(snap, Options{Sort: key, Collapsed: map[string]bool{"p": true, "q": true}})); got != "▶ q | ▶ p" {
		t.Errorf("groups by psi: %s", got)
	}
}

func TestCleanInvisible(t *testing.T) {
	for in, want := range map[string]string{
		"a\u202eb\u200bc\u2028d\u009b":     "a?b?c?d?",              // direction override, zero width space, line separator, C1
		"e\u0301 ü 日本 👨\u200d👩":            "e\u0301 ü 日本 👨\u200d👩", // ordinary marks and joined emoji stay
		"x" + strings.Repeat("\u0301", 50): "x" + strings.Repeat("\u0301", maxMarks),
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPidsColumnWidth(t *testing.T) {
	big := usage(1, 1)
	big.Pids, big.PidsLimit = 102, 32768
	snap := Snapshot{Entries: []Entry{
		{ct("a", "p", "a", "1", "running", ""), usage(1, 1)},
		{ct("b", "p", "b", "1", "running", ""), big},
	}}
	width := func(rows []Row) int {
		cols := ContainerColsOf(Rates, rows)
		return cols[slices.IndexFunc(cols, func(c Col) bool { return c.Title == "PIDS" })].Width
	}
	rows := Build(snap, Options{})
	if got := width(rows); got != len("102/32768") {
		t.Errorf("width %d, want %d", got, len("102/32768"))
	}
	if got := width(rows[:1]); got != 7 { // the project row: no limit
		t.Errorf("width without long values %d, want 7", got)
	}
	cells := Format(&rows[len(rows)-1], time.Time{})
	if cells.Pids != "102/32768" {
		t.Errorf("cell %q", cells.Pids)
	}
}
