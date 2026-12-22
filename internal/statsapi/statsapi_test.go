package statsapi

import (
	"fmt"
	"net"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
	"github.com/dpiegdon/dop/internal/sample"
)

const hostMem = 16 << 30

var t0 = time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)

func startFake(t *testing.T) (*fakedocker.Daemon, *Source) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := fakedocker.New()
	d.SetInfo(8, hostMem)
	go d.Serve(l)
	t.Cleanup(d.Close)
	c, err := docker.NewClient("unix://" + sock)
	if err != nil {
		t.Fatal(err)
	}
	return d, New(c)
}

// reading is the content of a stats document. A zero read is left out.
type reading struct {
	read                time.Time
	cpu, throttled      uint64
	memLimit            uint64
	diskRead, diskWrite uint64
	rx, tx              uint64
	noNet               bool
}

func (r reading) doc() map[string]any {
	doc := map[string]any{
		"cpu_stats": map[string]any{
			"cpu_usage":       map[string]any{"total_usage": r.cpu},
			"online_cpus":     4,
			"throttling_data": map[string]any{"throttled_periods": r.throttled},
		},
		"memory_stats": map[string]any{
			"usage": 3000, "limit": r.memLimit, "stats": map[string]any{"inactive_file": 1000},
		},
		"pids_stats": map[string]any{"current": 7, "limit": 50},
		"blkio_stats": map[string]any{"io_service_bytes_recursive": []map[string]any{
			{"op": "read", "value": r.diskRead}, {"op": "write", "value": r.diskWrite},
		}},
	}
	if !r.read.IsZero() {
		doc["read"] = r.read.Format(time.RFC3339Nano)
	}
	if !r.noNet {
		doc["networks"] = map[string]any{"eth0": map[string]any{"rx_bytes": r.rx, "tx_bytes": r.tx}}
	}
	return doc
}

// sampleOne serves r for container a and samples just that.
func sampleOne(d *fakedocker.Daemon, s *Source, now time.Time, r reading) sample.Metrics {
	d.SetStats("a", r.doc())
	_, m := s.Sample(now, []sample.Target{{ID: "a", Pid: 1}})
	return m["a"]
}

func TestRates(t *testing.T) {
	d, s := startFake(t)
	target := []sample.Target{{ID: "a", Pid: 1, CPULimit: 1.5}}

	d.SetStats("a", reading{
		read: t0, cpu: 1e9, throttled: 5, memLimit: 1 << 30,
		diskRead: 1000, diskWrite: 2000, rx: 100, tx: 200,
	}.doc())
	host, m := s.Sample(t0, target)
	if want := (sample.Host{CPUs: 8, MemTotal: hostMem}); host != want {
		t.Errorf("host: got %+v, want %+v", host, want)
	}
	want := sample.Metrics{
		OK: true, CPULimit: 1.5, MemUsage: 2000, MemLimit: 1 << 30,
		Pids: 7, PidsLimit: 50, NetOK: true,
		CPUTime: time.Second, DiskReadBytes: 1000, DiskWriteBytes: 2000, NetRxBytes: 100, NetTxBytes: 200,
	}
	if m["a"] != want {
		t.Errorf("first sample:\ngot  %+v\nwant %+v", m["a"], want)
	}

	// The local clock says 5s, but the daemon's 2s count.
	d.SetStats("a", reading{
		read: t0.Add(2 * time.Second), cpu: 4e9, throttled: 9, memLimit: 1 << 30,
		diskRead: 5000, diskWrite: 3000, rx: 1100, tx: 600,
	}.doc())
	_, m = s.Sample(t0.Add(5*time.Second), target)
	want.HasRates = true
	want.CPUPercent = 150
	want.Throttled = 4
	want.DiskRead, want.DiskWrite = 2000, 500
	want.NetRx, want.NetTx = 500, 200
	want.CPUTime = 4 * time.Second
	want.DiskReadBytes, want.DiskWriteBytes = 5000, 3000
	want.NetRxBytes, want.NetTxBytes = 1100, 600
	if m["a"] != want {
		t.Errorf("second sample:\ngot  %+v\nwant %+v", m["a"], want)
	}
}

func TestRatesWithoutReadTime(t *testing.T) {
	d, s := startFake(t)
	sampleOne(d, s, t0, reading{read: t0, cpu: 1e9})
	m := sampleOne(d, s, t0.Add(4*time.Second), reading{cpu: 3e9})
	if !m.HasRates || m.CPUPercent != 50 {
		t.Errorf("got %+v, want 50%% CPU", m)
	}
}

func TestCounterReset(t *testing.T) {
	d, s := startFake(t)
	sampleOne(d, s, t0, reading{read: t0, cpu: 9e9, throttled: 9, diskRead: 900, diskWrite: 900, rx: 900, tx: 900})
	at := t0.Add(time.Second)
	m := sampleOne(d, s, at, reading{read: at, cpu: 1e9, throttled: 1, diskRead: 100, diskWrite: 100, rx: 100, tx: 100})
	if !m.HasRates || m.CPUPercent != 0 || m.Throttled != 0 || m.DiskRead != 0 || m.DiskWrite != 0 || m.NetRx != 0 || m.NetTx != 0 {
		t.Errorf("after reset: got %+v, want zero rates", m)
	}
	at = at.Add(time.Second)
	m = sampleOne(d, s, at, reading{read: at, cpu: 2e9, throttled: 2, diskRead: 200, diskWrite: 200, rx: 200, tx: 200})
	if m.CPUPercent != 100 || m.Throttled != 1 || m.DiskRead != 100 || m.NetTx != 100 {
		t.Errorf("reset did not move the baseline: got %+v", m)
	}
}

func TestMinInterval(t *testing.T) {
	d, s := startFake(t)
	sampleOne(d, s, t0, reading{read: t0, cpu: 0})
	at := t0.Add(50 * time.Millisecond)
	if m := sampleOne(d, s, at, reading{read: at, cpu: 1e9}); !m.OK || m.HasRates || m.CPUPercent != 0 {
		t.Errorf("50ms after first sample: got %+v, want no rates", m)
	}
	at = t0.Add(time.Second)
	if m := sampleOne(d, s, at, reading{read: at, cpu: 1e9}); !m.HasRates || m.CPUPercent != 100 {
		t.Errorf("1s: got %+v, want 100%%", m)
	}
	// Plenty of local time passes, but the daemon repeats its reading.
	if m := sampleOne(d, s, at.Add(time.Minute), reading{read: at.Add(99 * time.Millisecond), cpu: 5e9}); !m.HasRates || m.CPUPercent != 100 {
		t.Errorf("99ms later: got %+v, want the previous rates", m)
	}
	if m := sampleOne(d, s, at.Add(time.Minute), reading{read: at.Add(100 * time.Millisecond), cpu: 1.05e9}); m.CPUPercent != 50 {
		t.Errorf("100ms later: got %+v, want 50%% from the old baseline", m)
	}
}

func TestMemLimit(t *testing.T) {
	d, s := startFake(t)
	for _, tt := range []struct{ limit, want uint64 }{
		{0, 0}, {hostMem - 1, hostMem - 1}, {hostMem, 0}, {hostMem + 1, 0},
	} {
		if m := sampleOne(d, s, t0, reading{read: t0, memLimit: tt.limit}); !m.OK || m.MemLimit != tt.want {
			t.Errorf("limit %d: got %+v, want limit %d", tt.limit, m, tt.want)
		}
	}
}

func TestHostNet(t *testing.T) {
	d, s := startFake(t)
	targets := []sample.Target{{ID: "flag", HostNet: true}, {ID: "none"}}
	for i := range 2 {
		at := t0.Add(time.Duration(i) * time.Second)
		n := uint64(i) * 1000
		d.SetStats("flag", reading{read: at, rx: n, tx: n}.doc())
		d.SetStats("none", reading{read: at, noNet: true}.doc())
		_, m := s.Sample(at, targets)
		for id, got := range m {
			if !got.OK || got.NetOK || got.NetRx != 0 || got.NetTx != 0 {
				t.Errorf("sample %d of %s: got %+v, want no network", i, id, got)
			}
		}
	}
}

func TestFailedFetchKeepsState(t *testing.T) {
	d, s := startFake(t)
	s.timeout = time.Second
	targets := []sample.Target{{ID: "good"}, {ID: "fails"}, {ID: "slow"}, {ID: "unknown"}, {ID: "stopped"}}
	set := func(at time.Time, cpu uint64) {
		for _, id := range []string{"good", "fails", "slow"} {
			d.SetStats(id, reading{read: at, cpu: cpu}.doc())
		}
	}
	d.SetStats("stopped", map[string]any{"read": "0001-01-01T00:00:00Z", "cpu_stats": map[string]any{}})

	set(t0, 1e9)
	s.Sample(t0, targets)

	d.FailStats("fails", 500)
	d.SetStatsDelay("slow", time.Hour)
	set(t0.Add(time.Second), 2e9)
	_, m := s.Sample(t0.Add(time.Second), targets)
	if got := m["good"]; !got.OK || got.CPUPercent != 100 {
		t.Errorf("good: got %+v, want 100%%", got)
	}
	for _, id := range []string{"fails", "slow", "unknown", "stopped"} {
		if got, ok := m[id]; !ok || got != (sample.Metrics{}) {
			t.Errorf("%s: got %+v (present %v), want zero metrics", id, got, ok)
		}
	}

	d.FailStats("fails", 0)
	d.SetStatsDelay("slow", 0)
	set(t0.Add(2*time.Second), 2e9)
	_, m = s.Sample(t0.Add(2*time.Second), targets)
	for _, id := range []string{"fails", "slow"} {
		if got := m[id]; !got.HasRates || got.CPUPercent != 50 {
			t.Errorf("%s: got %+v, want 50%% from the baseline before the failure", id, got)
		}
	}
}

func TestStateDropped(t *testing.T) {
	d, s := startFake(t)
	sampleOne(d, s, t0, reading{read: t0})
	s.Sample(t0.Add(time.Second), nil)
	if len(s.containers) != 0 {
		t.Errorf("state kept for vanished target: %v", s.containers)
	}
	at := t0.Add(2 * time.Second)
	if m := sampleOne(d, s, at, reading{read: at}); !m.OK || m.HasRates {
		t.Errorf("returned target: got %+v, want no rates", m)
	}
}

func TestRestartResetsBaseline(t *testing.T) {
	d, s := startFake(t)
	sampleOne(d, s, t0, reading{read: t0, cpu: 1})
	at := t0.Add(time.Second)
	d.SetStats("a", reading{read: at, cpu: 9e9}.doc())
	_, m := s.Sample(at, []sample.Target{{ID: "a", Pid: 2}})
	if got := m["a"]; !got.OK || got.HasRates {
		t.Errorf("got %+v, want no rates after a restart", got)
	}
}

func TestManyTargets(t *testing.T) {
	d, s := startFake(t)
	var targets []sample.Target
	for i := range 5 * maxFetches {
		id := fmt.Sprintf("c%d", i)
		targets = append(targets, sample.Target{ID: id})
		d.SetStats(id, reading{read: t0, memLimit: uint64(i + 1)}.doc())
	}
	_, m := s.Sample(t0, targets)
	for i, tg := range targets {
		if got := m[tg.ID]; !got.OK || got.MemLimit != uint64(i+1) {
			t.Errorf("%s: got %+v", tg.ID, got)
		}
		if n := d.StatsRequests(tg.ID); n != 1 {
			t.Errorf("%s: %d requests, want 1", tg.ID, n)
		}
	}
}

func TestInfoCaching(t *testing.T) {
	d, s := startFake(t)
	check := func(after time.Duration, wantCPUs, wantRequests int) {
		t.Helper()
		host, _ := s.Sample(t0.Add(after), nil)
		if host.CPUs != wantCPUs {
			t.Errorf("%v: got %d CPUs, want %d", after, host.CPUs, wantCPUs)
		}
		if n := d.InfoRequests(); n != wantRequests {
			t.Errorf("%v: %d info requests, want %d", after, n, wantRequests)
		}
	}
	check(0, 8, 1)
	d.SetInfo(16, hostMem)
	check(59*time.Second, 8, 1)
	check(60*time.Second, 16, 2)
	d.FailInfo(500)
	check(120*time.Second, 16, 3)
	check(121*time.Second, 16, 3)
}

func TestInfoFallback(t *testing.T) {
	d, s := startFake(t)
	d.FailInfo(500)
	d.SetStats("a", reading{read: t0, memLimit: 1 << 20}.doc())
	targets := []sample.Target{{ID: "a"}}
	host, m := s.Sample(t0, targets)
	if want := (sample.Host{CPUs: 4}); host != want {
		t.Errorf("got %+v, want %+v", host, want)
	}
	if got := m["a"]; !got.OK || got.MemLimit != 0 {
		t.Errorf("got %+v, want no limit while host memory is unknown", got)
	}
	d.FailInfo(0)
	host, m = s.Sample(t0.Add(time.Second), targets)
	if host.CPUs != 8 || m["a"].MemLimit != 1<<20 {
		t.Errorf("after recovery: got %+v %+v", host, m["a"])
	}
}

func TestProcesses(t *testing.T) {
	d, s := startFake(t)
	d.SetTop("a", []string{"PID", "PPID", "UID", "STAT", "NLWP", "RSS", "COMMAND"}, [][]string{
		{"200", "100", "1000", "Sl+", "4", "2048", "/usr/bin/python3 -m http.server --bind 0.0.0.0"},
		{"100", "1", "0", "Ss", "1", "512", "sh -c 'a  b'"},
		{"300", "100", "0", "Z", "1", "0", "[sh] <defunct>"},
		{"301", "2", "0", "I", "1", "0", "[kworker/0:1]"},
		{"302", "100", "nobody", "", "x", "-", ""},
		{"303", "100", "0", "R", "1", "1", "[ -f /x ]"},
		{"junk", "1", "0", "S", "1", "1", "x"},
		{"400", "1"},
		nil,
	})
	got, ok := s.Processes(t0, sample.Target{ID: "a"})
	want := []sample.Process{
		{Pid: 100, PPid: 1, UID: 0, State: 'S', Threads: 1, RSS: 512 << 10, Comm: "sh", Cmdline: "sh -c 'a  b'"},
		{Pid: 200, PPid: 100, UID: 1000, State: 'S', Threads: 4, RSS: 2 << 20, Comm: "python3", Cmdline: "/usr/bin/python3 -m http.server --bind 0.0.0.0"},
		{Pid: 300, PPid: 100, State: 'Z', Threads: 1, Comm: "sh"},
		{Pid: 301, PPid: 2, State: 'I', Threads: 1, Comm: "kworker/0:1"},
		{Pid: 302, PPid: 100, UID: -1, State: '?'},
		{Pid: 303, PPid: 100, State: 'R', Threads: 1, RSS: 1 << 10, Comm: "[", Cmdline: "[ -f /x ]"},
	}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("ok %v\ngot  %+v\nwant %+v", ok, got, want)
	}
	if args := d.TopArgs("a"); args != "-eo pid,ppid,uid,stat,nlwp,rss,args" {
		t.Errorf("daemon got ps_args %q", args)
	}
}

func TestProcessesColumns(t *testing.T) {
	d, s := startFake(t)
	d.SetTop("a", []string{"cmd", "rss", "nlwp", "s", "uid", "ppid", "pid"},
		[][]string{{"/bin/x y", "1", "2", "R", "3", "4", "5"}})
	got, ok := s.Processes(t0, sample.Target{ID: "a"})
	want := []sample.Process{{Pid: 5, PPid: 4, UID: 3, State: 'R', Threads: 2, RSS: 1024, Comm: "x", Cmdline: "/bin/x y"}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("other titles: ok %v, got %+v, want %+v", ok, got, want)
	}

	all := []string{"PID", "PPID", "UID", "STAT", "NLWP", "RSS", "COMMAND"}
	for i, missing := range all {
		titles := slices.Concat(all[:i], all[i+1:])
		d.SetTop("a", titles, [][]string{{"1", "1", "1", "1", "1", "1"}})
		if got, ok := s.Processes(t0, sample.Target{ID: "a"}); ok {
			t.Errorf("without %s: got %+v, want not ok", missing, got)
		}
	}
	if _, ok := s.Processes(t0, sample.Target{ID: "unknown"}); ok {
		t.Error("unknown container: want not ok")
	}
}

func TestTotals(t *testing.T) {
	d, s := startFake(t)
	m := sampleOne(d, s, t0, reading{read: t0, cpu: 2500e6, diskRead: 10, diskWrite: 20, rx: 30, tx: 40})
	if m.HasRates || m.CPUTime != 2500*time.Millisecond || m.DiskReadBytes != 10 || m.DiskWriteBytes != 20 || m.NetRxBytes != 30 || m.NetTxBytes != 40 {
		t.Errorf("first sample: %+v", m)
	}
	d.SetStats("h", reading{read: t0, cpu: 1e9, rx: 30, tx: 40}.doc())
	_, ms := s.Sample(t0, []sample.Target{{ID: "h", HostNet: true}})
	if m := ms["h"]; m.CPUTime != time.Second || m.NetRxBytes != 0 || m.NetTxBytes != 0 {
		t.Errorf("host network: %+v", m)
	}
	// Processes from docker top have no totals.
	d.SetTop("a", []string{"PID", "PPID", "UID", "STAT", "NLWP", "RSS", "COMMAND"}, [][]string{{"1", "0", "0", "S", "1", "1", "x"}})
	if ps, _ := s.Processes(t0, sample.Target{ID: "a"}); len(ps) != 1 || ps[0].CPUTimeOK || ps[0].IOOK {
		t.Errorf("processes: %+v", ps)
	}
}
