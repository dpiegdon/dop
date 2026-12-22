package table

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
)

var totalsTime = time.Date(2026, 1, 10, 12, 3, 10, 0, time.Local)

// counted returns metrics with totals and no rates, as on a first sample.
func counted(cpu time.Duration, rx, tx, read, write uint64) sample.Metrics {
	return sample.Metrics{
		OK: true, NetOK: true, CPUTime: cpu,
		NetRxBytes: rx, NetTxBytes: tx, DiskReadBytes: read, DiskWriteBytes: write,
	}
}

func totalsSnapshot(at time.Time, web1, web2, db sample.Metrics) Snapshot {
	return Snapshot{Time: at, Entries: []Entry{
		{ct("shop-web-1", "shop", "web", "1", "running", ""), web1},
		{ct("shop-web-2", "shop", "web", "2", "running", ""), web2},
		{ct("shop-db-1", "shop", "db", "1", "running", ""), db},
	}}
}

// cells formats the rows of snap under tot by display name.
func cells(snap Snapshot, opts Options) map[string]Cells {
	out := map[string]Cells{}
	rows := Build(snap, opts)
	for i := range rows {
		out[rows[i].Name] = Format(&rows[i], snap.Time)
	}
	return out
}

func TestModeCycle(t *testing.T) {
	m := Rates
	var notes []string
	for range 4 {
		notes = append(notes, m.PerSecond())
		m = m.Next()
	}
	if m != SinceSwitch || strings.Join(notes, ",") != "/s,,,/s" {
		t.Errorf("mode %v, units %q", m, notes)
	}
}

func TestTotalsSinceStart(t *testing.T) {
	snap := totalsSnapshot(totalsTime,
		counted(90*time.Second, 1000, 2000, 3000, 4000),
		counted(30*time.Second, 24, 48, 72, 96),
		counted(5*time.Second, 0, 0, 1<<20, 0))
	got := cells(snap, Options{Totals: Totals{Mode: SinceStart}})
	for name, want := range map[string][3]string{
		"shop":   {"2m05s", "1.0K/2.0K", "1.0M/4.0K"},
		"web ×2": {"2m00s", "1.0K/2.0K", "3.0K/4.0K"},
		"web-1":  {"1m30s", "1.0K/2.0K", "2.9K/3.9K"},
		"db":     {"5.0s", "0/0", "1.0M/0"},
	} {
		if c := got[name]; c.CPU != want[0] || c.Net != want[1] || c.Disk != want[2] {
			t.Errorf("%s: %q %q %q, want %q", name, c.CPU, c.Net, c.Disk, want)
		}
	}
	// Rates mode shows nothing before there are rates.
	if c := cells(snap, Options{})["web-1"]; c.CPU != "" || c.Net != "" || c.Disk != "" {
		t.Errorf("rates without rates: %+v", c)
	}
}

func TestTotalsSinceSwitch(t *testing.T) {
	at := func(s int) time.Time { return totalsTime.Add(time.Duration(s) * time.Second) }
	base := NewBaseline()
	tot := Totals{Mode: SinceSwitch, Base: base}
	if tot.Note() != "totals since now" {
		t.Errorf("note before a snapshot: %q", tot.Note())
	}
	base.Observe(&Snapshot{}) // no snapshot yet: nothing is captured
	first := totalsSnapshot(at(0),
		counted(10*time.Second, 100, 100, 100, 100),
		counted(20*time.Second, 200, 200, 200, 200),
		sample.Metrics{}) // db is not running
	base.Observe(&first)
	if tot.Note() != "totals since 12:03:10" || !base.At.Equal(at(0)) {
		t.Errorf("note %q, at %v", tot.Note(), base.At)
	}
	if c := cells(first, Options{Totals: tot})["shop"]; c.CPU != "0.0s" || c.Net != "0/0" || c.Disk != "0/0" {
		t.Errorf("at the switch: %+v", c)
	}

	// web-2 restarted: its counters are below the baseline. db started.
	second := totalsSnapshot(at(5),
		counted(12*time.Second, 150, 100, 100, 600),
		counted(1*time.Second, 50, 0, 0, 0),
		counted(3*time.Second, 7, 7, 7, 7))
	base.Observe(&second)
	if !base.At.Equal(at(0)) {
		t.Errorf("baseline time moved to %v", base.At)
	}
	got := cells(second, Options{Totals: tot})
	for name, want := range map[string][3]string{
		"web-1": {"2.0s", "50/0", "0/500"},
		"web-2": {"1.0s", "50/0", "0/0"},
		"db":    {"3.0s", "7/7", "7/7"},
		"shop":  {"6.0s", "107/7", "7/507"},
	} {
		if c := got[name]; c.CPU != want[0] || c.Net != want[1] || c.Disk != want[2] {
			t.Errorf("%s: %q %q %q, want %q", name, c.CPU, c.Net, c.Disk, want)
		}
	}

	// After the restart web-2 counts from zero, also once past its old
	// baseline.
	third := totalsSnapshot(at(10),
		counted(12*time.Second, 150, 100, 100, 600),
		counted(25*time.Second, 300, 300, 300, 300),
		counted(3*time.Second, 7, 7, 7, 7))
	base.Observe(&third)
	if c := cells(third, Options{Totals: tot})["web-2"]; c.CPU != "25.0s" || c.Net != "300/300" {
		t.Errorf("web-2 after its restart: %+v", c)
	}
}

func TestTotalsSort(t *testing.T) {
	// Rates and totals order the containers differently.
	mk := func(rate float64, cpu time.Duration, bytes uint64) sample.Metrics {
		m := counted(cpu, bytes, bytes, bytes, bytes)
		m.HasRates, m.CPUPercent, m.NetRx, m.DiskRead = true, rate, rate, rate
		return m
	}
	snap := totalsSnapshot(totalsTime, mk(10, time.Hour, 1), mk(20, time.Minute, 100), mk(30, time.Second, 10))
	for _, key := range []SortKey{SortCPU, SortNet, SortDisk} {
		rates := names(Build(snap, Options{Sort: key, Flat: true}))
		totals := names(Build(snap, Options{Sort: key, Flat: true, Totals: Totals{Mode: SinceStart}}))
		if rates != "shop-db-1 | shop-web-2 | shop-web-1" {
			t.Errorf("%v by rates: %s", key, rates)
		}
		want := "shop-web-2 | shop-db-1 | shop-web-1"
		if key == SortCPU {
			want = "shop-web-1 | shop-web-2 | shop-db-1"
		}
		if totals != want {
			t.Errorf("%v by totals: %s, want %s", key, totals, want)
		}
	}
	if SortCPU.Title(Rates) != "CPU%" || SortCPU.Title(SinceStart) != "TIME" || SortNet.Title(SinceSwitch) != "NET rx/tx" {
		t.Error("sort titles")
	}
}

func TestTotalsDenied(t *testing.T) {
	mk := func(name string, m sample.Metrics) Entry {
		return Entry{M: m, C: &docker.Container{ID: name, Name: name, State: "running",
			Labels: map[string]string{docker.LabelProject: "p", docker.LabelService: name}}}
	}
	denied := sample.Metrics{OK: true, NetDenied: true, CPUTime: time.Second}
	snap := Snapshot{Time: totalsTime, Entries: []Entry{mk("a", counted(time.Second, 1024, 0, 0, 0)), mk("b", denied)}}
	for _, mode := range []Mode{SinceSwitch, SinceStart} {
		got := cells(snap, Options{Totals: Totals{Mode: mode}})
		for name, want := range map[string]string{"p": "≥1.0K/0", "a": "1.0K/0", "b": "?"} {
			if got[name].Net != want {
				t.Errorf("mode %v, %s: net %q, want %q", mode, name, got[name].Net, want)
			}
		}
	}

	p := sample.Process{Pid: 1, CPUTimeOK: true, CPUTime: 2 * time.Second, IODenied: true}
	for _, mode := range []Mode{SinceSwitch, SinceStart} {
		row := BuildProcs([]sample.Process{p}, ProcOptions{Totals: Totals{Mode: mode}})[0]
		c := row.Grid()
		if c[4][0].Text != "2.0s" || c[7][0].Text != "?" || c[8][0].Text != "?" {
			t.Errorf("mode %v: process cells %v", mode, c)
		}
	}
}

func TestProcTotals(t *testing.T) {
	procs := []sample.Process{
		{Pid: 1, StartTime: 5, CPUTimeOK: true, CPUTime: time.Minute, IOOK: true, ReadBytes: 10, WriteBytes: 10,
			HasRates: true, CPUPercent: 1, ReadRate: 100},
		{Pid: 2, StartTime: 6, CPUTimeOK: true, CPUTime: time.Second, IOOK: true, ReadBytes: 5000, WriteBytes: 0,
			HasRates: true, CPUPercent: 50, ReadRate: 1},
		{Pid: 3}, // from docker top: no totals
	}
	pids := func(opts ProcOptions) string { return fmt.Sprint(procPids(BuildProcs(procs, opts))) }
	if got := pids(ProcOptions{Sort: ProcCPU}); got != "[2 1 3]" {
		t.Errorf("by CPU rate: %s", got)
	}
	start := Totals{Mode: SinceStart}
	if got := pids(ProcOptions{Sort: ProcCPU, Totals: start}); got != "[1 2 3]" {
		t.Errorf("by CPU time: %s", got)
	}
	if got := pids(ProcOptions{Sort: ProcRead, Totals: start}); got != "[2 1 3]" {
		t.Errorf("by bytes read: %s", got)
	}
	if got := pids(ProcOptions{Sort: ProcWrite, Totals: start}); got != "[1 2 3]" {
		t.Errorf("by bytes written: %s", got)
	}

	snap := Snapshot{Time: totalsTime, ProcsFor: "c", ProcsOK: true, Procs: procs}
	base := NewBaseline()
	base.Observe(&snap)
	snap.Procs = []sample.Process{
		{Pid: 1, StartTime: 5, CPUTimeOK: true, CPUTime: time.Minute + 3*time.Second, IOOK: true, ReadBytes: 2058, WriteBytes: 10},
		{Pid: 2, StartTime: 7, CPUTimeOK: true, CPUTime: time.Second}, // the PID was reused
		{Pid: 3},
	}
	base.Observe(&snap)
	rows := BuildProcs(snap.Procs, ProcOptions{Sort: ProcPID, Totals: Totals{Mode: SinceSwitch, Base: base}})
	var got []string
	for i := range rows {
		c := rows[i].Grid()
		got = append(got, c[4][0].Text+" "+c[7][0].Text+" "+c[8][0].Text)
	}
	if strings.Join(got, "|") != "3.0s 2.0K 0|1.0s  |  " {
		t.Errorf("since the switch: %q", got)
	}
	if c := ProcColsFor(SinceSwitch); c[4].Title != "TIME" || c[7].Title != "READ" || c[8].Title != "WRITE" {
		t.Errorf("titles %v", c)
	}
	if ProcRead.Title(SinceStart) != "READ" || ProcWrite.Title(SinceStart) != "WRITE" || ProcCPU.Title(Rates) != "CPU%" {
		t.Error("process sort titles")
	}
}

func TestProcsSeenAfterTheSwitch(t *testing.T) {
	// The process list of a container first shown after the switch counts
	// from when it was first shown.
	snap := Snapshot{Time: totalsTime}
	base := NewBaseline()
	base.Observe(&snap)
	snap.ProcsFor, snap.ProcsOK = "c", true
	snap.Procs = []sample.Process{{Pid: 1, CPUTimeOK: true, CPUTime: time.Hour}}
	base.Observe(&snap)
	snap.Procs[0].CPUTime += time.Second
	snap.Procs = append(snap.Procs, sample.Process{Pid: 2, CPUTimeOK: true, CPUTime: time.Minute})
	base.Observe(&snap)
	tot := Totals{Mode: SinceSwitch, Base: base}
	if a, b := tot.Process(&snap.Procs[0]), tot.Process(&snap.Procs[1]); a.CPU != time.Second || b.CPU != time.Minute {
		t.Errorf("got %v and %v", a.CPU, b.CPU)
	}
}

func TestTrafficTotals(t *testing.T) {
	first := sample.IfRate{NoRates: true, RxBytes: 900, TxBytes: 2000}
	later := sample.IfRate{Rx: 10, Tx: 20, RxBytes: 2948, TxBytes: 2000}
	traffic := func(tot Totals, r sample.IfRate) string {
		rx, tx, ok := tot.Traffic(IfaceKey("br-x"), r)
		if !ok {
			return "-"
		}
		return rx + "/" + tx
	}
	snap := Snapshot{Time: totalsTime, IfRates: map[string]sample.IfRate{"br-x": first}}
	base := NewBaseline()
	base.Observe(&snap)
	for _, tt := range []struct {
		tot  Totals
		r    sample.IfRate
		want string
	}{
		{Totals{}, first, "-"},
		{Totals{}, later, "10/20"},
		{Totals{Mode: SinceStart}, first, "900/2.0K"},
		{Totals{Mode: SinceSwitch, Base: base}, first, "0/0"},
		{Totals{Mode: SinceSwitch, Base: base}, later, "2.0K/0"},
		{Totals{Mode: SinceStart}, sample.IfRate{Denied: true}, "-"},
	} {
		if got := traffic(tt.tot, tt.r); got != tt.want {
			t.Errorf("mode %v, %+v: %q, want %q", tt.tot.Mode, tt.r, got, tt.want)
		}
	}

	nets := Snapshot{
		Networks: []*docker.Network{{ID: "0123456789abcdef", Name: "n", Driver: "bridge"}},
		IfRates:  map[string]sample.IfRate{"br-0123456789ab": first},
	}
	traffic6 := func(rows []ResourceRow) string { return rows[len(rows)-1].Cells[6][0].Text }
	if got := traffic6(NetworkRows(nets, ResourceOptions{})); got != "" {
		t.Errorf("rates before there are any: %q", got)
	}
	if got := traffic6(NetworkRows(nets, ResourceOptions{Totals: Totals{Mode: SinceStart}})); got != "900/2.0K" {
		t.Errorf("totals: %q", got)
	}
}

func TestCPUTime(t *testing.T) {
	for _, tt := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Second, "0.0s"},
		{0, "0.0s"},
		{12345 * time.Millisecond, "12.3s"},
		{time.Minute - time.Millisecond, "59.9s"},
		{time.Minute, "1m00s"},
		{4*time.Minute + 5*time.Second, "4m05s"},
		{time.Hour - time.Millisecond, "59m59s"},
		{time.Hour, "1h00m"},
		{83 * time.Minute, "1h23m"},
		{24*time.Hour - time.Millisecond, "23h59m"},
		{24 * time.Hour, "1d00h"},
		{51 * time.Hour, "2d03h"},
		{100*24*time.Hour - time.Millisecond, "99d23h"},
		{100 * 24 * time.Hour, "100d"},
		{1<<63 - 1, "106751d"},
	} {
		if got := CPUTime(tt.d); got != tt.want {
			t.Errorf("CPUTime(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

func TestTotalsColumnsFit(t *testing.T) {
	cols := ContainerColsFor(SinceStart)
	if cols[3].Title != "TIME" || cols[3].Width < len("TIME") {
		t.Fatalf("CPU column %+v", cols[3])
	}
	// Every CPU time below 273 years fits the column.
	for _, d := range []time.Duration{59 * time.Minute, 99*24*time.Hour + 23*time.Hour, 99999 * 24 * time.Hour} {
		if n := len(CPUTime(d)); n > cols[3].Width {
			t.Errorf("%v is %d wide", d, n)
		}
	}
	for _, c := range ProcColsFor(SinceStart) {
		if len(c.Title) > c.Width && !c.Flex {
			t.Errorf("process title %q is wider than %d", c.Title, c.Width)
		}
	}
}
