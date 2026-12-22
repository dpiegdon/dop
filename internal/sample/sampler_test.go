package sample

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

const (
	id1 = "aaaa1111bbbb2222cccc3333dddd4444eeee5555ffff6666aaaa1111bbbb2222"
	id2 = "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
)

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

// at is the time ms milliseconds after t0.
func at(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

// fakeTree is a fake cgroup root and proc root under a temp dir.
type fakeTree struct {
	t      *testing.T
	cgroup string
	proc   string
}

func newFakeTree(t *testing.T) *fakeTree {
	t.Helper()
	d := t.TempDir()
	f := &fakeTree{t: t, cgroup: filepath.Join(d, "cgroup"), proc: filepath.Join(d, "proc")}
	for _, p := range []string{f.cgroup, f.proc} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *fakeTree) sampler() *Sampler {
	return New(Config{CgroupRoot: f.cgroup, ProcRoot: f.proc})
}

func (f *fakeTree) write(path, content string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// cg returns the absolute path of a cgroup directory relative to the root.
func (f *fakeTree) cg(rel string) string { return filepath.Join(f.cgroup, rel) }

// cgFile writes one file into a cgroup directory.
func (f *fakeTree) cgFile(rel, name, content string) {
	f.write(filepath.Join(f.cg(rel), name), content)
}

// procFile writes /proc/PID/name.
func (f *fakeTree) procFile(pid int, name, content string) {
	f.write(filepath.Join(f.proc, strconv.Itoa(pid), name), content)
}

// setPidCgroup makes /proc/PID/cgroup point at path.
func (f *fakeTree) setPidCgroup(pid int, path string) {
	f.procFile(pid, "cgroup", "0::"+path+"\n")
}

// counters writes the counter files of a cgroup.
func (f *fakeTree) counters(rel string, usageUsec, throttled, rbytes, wbytes uint64) {
	f.cgFile(rel, "cpu.stat", fmt.Sprintf(
		"usage_usec %d\nuser_usec 0\nsystem_usec 0\nnr_periods 10\nnr_throttled %d\nthrottled_usec 0\n",
		usageUsec, throttled))
	f.cgFile(rel, "io.stat", fmt.Sprintf(
		"8:0 rbytes=%d wbytes=%d rios=1 wios=2 dbytes=0 dios=0\n", rbytes, wbytes))
}

// basic writes a minimal cgroup with memory files and no limits.
func (f *fakeTree) basic(rel string) {
	f.counters(rel, 0, 0, 0, 0)
	f.cgFile(rel, "cpu.max", "max 100000\n")
	f.cgFile(rel, "memory.current", "1000\n")
	f.cgFile(rel, "memory.stat", "anon 500\nfile 500\ninactive_file 0\n")
	f.cgFile(rel, "memory.max", "max\n")
	f.cgFile(rel, "memory.events", "low 0\nhigh 0\nmax 0\noom 0\noom_kill 0\n")
	f.cgFile(rel, "pids.current", "1\n")
	f.cgFile(rel, "pids.max", "max\n")
}

func netDev(lines ...string) string {
	s := "Inter-|   Receive                                                |  Transmit\n" +
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"
	for _, l := range lines {
		s += l + "\n"
	}
	return s
}

func netLine(iface string, rx, tx uint64) string {
	return fmt.Sprintf("%6s: %d 10 0 0 0 0 0 0 %d 20 0 0 0 0 0 0", iface, rx, tx)
}

func approx(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9*math.Max(1, math.Abs(want)) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func sampleOne(t *testing.T, s *Sampler, now time.Time, tg Target) Metrics {
	t.Helper()
	_, ms := s.Sample(now, []Target{tg})
	m, ok := ms[tg.ID]
	if !ok {
		t.Fatalf("no metrics for %s", tg.ID)
	}
	return m
}

func TestResolveLayouts(t *testing.T) {
	tests := []struct {
		name   string
		procCg string // "" means no /proc/PID/cgroup file
		pid    int
		cgDir  string // "" means none is to be found
	}{
		{"systemd", "/system.slice/docker-" + id1 + ".scope", 100, "system.slice/docker-" + id1 + ".scope"},
		{"cgroupfs", "/docker/" + id1, 100, "docker/" + id1},
		{"systemd sub-cgroup", "/system.slice/docker-" + id1 + ".scope/init", 100, "system.slice/docker-" + id1 + ".scope"},
		{"cgroupfs nested sub-cgroup", "/docker/" + id1 + "/a/b", 100, "docker/" + id1},
		{"probe systemd, pid 0", "", 0, "system.slice/docker-" + id1 + ".scope"},
		{"probe cgroupfs, no proc file", "", 100, "docker/" + id1},
		{"proc points at missing dir, probe", "/elsewhere/" + id1, 100, "docker/" + id1},
		{"root cgroup ignored", "/", 100, ""},
		{"nothing", "", 100, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeTree(t)
			f.basic("") // the root must never be picked up as a container
			if tc.procCg != "" {
				f.setPidCgroup(tc.pid, tc.procCg)
			}
			if tc.cgDir != "" {
				f.basic(tc.cgDir)
				f.cgFile(tc.cgDir, "pids.current", "42\n")
			}
			s := f.sampler()
			m := sampleOne(t, s, t0, Target{ID: id1, Pid: tc.pid, HostNet: true})
			if want := tc.cgDir != ""; m.OK != want {
				t.Fatalf("OK = %v, want %v", m.OK, want)
			}
			if !m.OK {
				if m != (Metrics{}) {
					t.Errorf("not OK but fields set: %+v", m)
				}
				return
			}
			if m.Pids != 42 {
				t.Errorf("Pids = %d, want 42 (wrong cgroup?)", m.Pids)
			}
			if got := s.containers[id1].dir; got != f.cg(tc.cgDir) {
				t.Errorf("dir = %s, want %s", got, f.cg(tc.cgDir))
			}
		})
	}
}

func TestContainerCgroupPath(t *testing.T) {
	tests := []struct{ path, id, want string }{
		{"/system.slice/docker-abc.scope/init", "abc", "/system.slice/docker-abc.scope"},
		{"/docker/abc", "abc", "/docker/abc"},
		{"/docker/abc/x/y", "abc", "/docker/abc"},
		{"/other/path", "abc", "/other/path"},
		{"", "abc", ""},
	}
	for _, tc := range tests {
		if got := containerCgroupPath(tc.path, tc.id); got != tc.want {
			t.Errorf("containerCgroupPath(%q, %q) = %q, want %q", tc.path, tc.id, got, tc.want)
		}
	}
}

func TestReresolve(t *testing.T) {
	f := newFakeTree(t)
	old := "system.slice/docker-" + id1 + ".scope"
	f.basic(old)
	s := f.sampler()
	tg := Target{ID: id1, Pid: 0, HostNet: true}
	if m := sampleOne(t, s, t0, tg); !m.OK {
		t.Fatal("first sample not OK")
	}

	// The cgroup moves: the cached dir becomes unreadable.
	if err := os.RemoveAll(f.cg(old)); err != nil {
		t.Fatal(err)
	}
	f.basic("docker/" + id1)
	m := sampleOne(t, s, t0.Add(time.Second), tg)
	if !m.OK {
		t.Fatal("not OK after cgroup moved")
	}
	if m.HasRates {
		t.Error("HasRates after cgroup recreated, want fresh baseline")
	}
	if got := s.containers[id1].dir; got != f.cg("docker/"+id1) {
		t.Errorf("dir = %s", got)
	}

	// Gone entirely.
	if err := os.RemoveAll(f.cg("docker/" + id1)); err != nil {
		t.Fatal(err)
	}
	if m := sampleOne(t, s, t0.Add(2*time.Second), tg); m.OK {
		t.Error("OK after cgroup removed")
	}
}

func TestPidChangeReresolves(t *testing.T) {
	f := newFakeTree(t)
	f.basic("docker/" + id1)
	f.basic("system.slice/docker-" + id1 + ".scope")
	f.setPidCgroup(1, "/docker/"+id1)
	f.setPidCgroup(2, "/system.slice/docker-"+id1+".scope")

	s := f.sampler()
	sampleOne(t, s, t0, Target{ID: id1, Pid: 1, HostNet: true})
	if got := s.containers[id1].dir; got != f.cg("docker/"+id1) {
		t.Fatalf("dir = %s", got)
	}
	m := sampleOne(t, s, t0.Add(time.Second), Target{ID: id1, Pid: 2, HostNet: true})
	if got := s.containers[id1].dir; got != f.cg("system.slice/docker-"+id1+".scope") {
		t.Errorf("dir after pid change = %s", got)
	}
	if m.HasRates {
		t.Error("HasRates after pid change, want first sample")
	}
}

func TestFirstSampleAndRates(t *testing.T) {
	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	f.setPidCgroup(7, "/docker/"+id1)
	f.counters(rel, 1_000_000, 3, 1000, 2000)
	f.cgFile(rel, "cpu.max", "200000 100000\n")
	f.cgFile(rel, "memory.current", "10000\n")
	f.cgFile(rel, "memory.stat", "anon 6000\nfile 4000\nactive_file 1000\ninactive_file 3000\n")
	f.cgFile(rel, "memory.max", "536870912\n")
	f.cgFile(rel, "memory.events", "low 0\nhigh 0\nmax 4\noom 2\noom_kill 2\noom_group_kill 0\n")
	f.cgFile(rel, "pids.current", "5\n")
	f.cgFile(rel, "pids.max", "100\n")
	f.procFile(7, "net/dev", netDev(netLine("lo", 999, 999), netLine("eth0", 100, 200)))

	s := f.sampler()
	tg := Target{ID: id1, Pid: 7}
	m := sampleOne(t, s, t0, tg)
	want := Metrics{
		OK:        true,
		CPULimit:  2,
		MemUsage:  7000,
		MemLimit:  536870912,
		OOMKills:  2,
		Pids:      5,
		PidsLimit: 100,
		NetOK:     true,

		CPUTime:        time.Second,
		DiskReadBytes:  1000,
		DiskWriteBytes: 2000,
		NetRxBytes:     100,
		NetTxBytes:     200,

		Memory: Memory{
			Current: Value{10000, true}, Anon: Value{6000, true}, File: Value{4000, true},
			ActiveFile: Value{1000, true}, InactiveFile: Value{3000, true},
			Events: MemoryEvents{
				Low: Value{0, true}, High: Value{0, true}, Max: Value{4, true}, OOM: Value{2, true}, OOMKill: Value{2, true},
			},
		},
	}
	if m != want {
		t.Fatalf("first sample\n got %+v\nwant %+v", m, want)
	}

	// One second later: 0.5 s of CPU, 2 more throttled periods.
	f.counters(rel, 1_500_000, 5, 1000+4096, 2000+8192)
	f.procFile(7, "net/dev", netDev(netLine("lo", 5000, 5000), netLine("eth0", 1100, 2200)))
	f.cgFile(rel, "memory.events", "oom_kill 3\n")
	m = sampleOne(t, s, t0.Add(time.Second), tg)
	if !m.OK || !m.HasRates {
		t.Fatalf("second sample OK=%v HasRates=%v", m.OK, m.HasRates)
	}
	approx(t, "CPUPercent", m.CPUPercent, 50)
	if m.Throttled != 2 {
		t.Errorf("Throttled = %d, want 2", m.Throttled)
	}
	approx(t, "DiskRead", m.DiskRead, 4096)
	approx(t, "DiskWrite", m.DiskWrite, 8192)
	approx(t, "NetRx", m.NetRx, 1000)
	approx(t, "NetTx", m.NetTx, 2000)
	if m.OOMKills != 3 {
		t.Errorf("OOMKills = %d, want 3", m.OOMKills)
	}

	// Two seconds later: 3 s of CPU in 2 s = 150%, no new throttling.
	f.counters(rel, 4_500_000, 5, 1000+4096, 2000+8192)
	m = sampleOne(t, s, t0.Add(3*time.Second), tg)
	approx(t, "CPUPercent", m.CPUPercent, 150)
	if m.Throttled != 0 {
		t.Errorf("Throttled = %d, want 0", m.Throttled)
	}
	approx(t, "DiskRead", m.DiskRead, 0)
	approx(t, "NetRx", m.NetRx, 0)
}

func TestMemory(t *testing.T) {
	tests := []struct {
		name, current, stat string
		want                uint64
	}{
		{"minus inactive_file", "10000", "inactive_file 2500\n", 7500},
		{"clamped at zero", "1000", "inactive_file 5000\n", 0},
		{"no memory.stat", "1000", "", 1000},
		{"garbage memory.stat", "1000", "inactive_file lots\n", 1000},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeTree(t)
			rel := "docker/" + id1
			f.basic(rel)
			f.cgFile(rel, "memory.current", tc.current+"\n")
			if tc.stat == "" {
				os.Remove(filepath.Join(f.cg(rel), "memory.stat"))
			} else {
				f.cgFile(rel, "memory.stat", tc.stat)
			}
			m := sampleOne(t, f.sampler(), t0, Target{ID: id1, HostNet: true})
			if m.MemUsage != tc.want {
				t.Errorf("MemUsage = %d, want %d", m.MemUsage, tc.want)
			}
		})
	}
}

func TestLimitsUnset(t *testing.T) {
	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	m := sampleOne(t, f.sampler(), t0, Target{ID: id1, HostNet: true})
	if m.CPULimit != 0 || m.MemLimit != 0 || m.PidsLimit != 0 {
		t.Errorf("limits with max: cpu %v mem %d pids %d", m.CPULimit, m.MemLimit, m.PidsLimit)
	}

	// Controllers not enabled: only cpu.stat exists.
	for _, name := range []string{"cpu.max", "memory.current", "memory.stat", "memory.max", "memory.events", "pids.current", "pids.max", "io.stat"} {
		os.Remove(filepath.Join(f.cg(rel), name))
	}
	m = sampleOne(t, f.sampler(), t0, Target{ID: id1, HostNet: true})
	if want := (Metrics{OK: true}); m != want {
		t.Errorf("only cpu.stat: got %+v, want %+v", m, want)
	}
}

func TestCPUMaxParsing(t *testing.T) {
	tests := []struct {
		in   string
		want float64
	}{
		{"max 100000\n", 0},
		{"200000 100000\n", 2},
		{"50000 100000", 0.5},
		{"150000 0\n", 0},
		{"garbage\n", 0},
		{"", 0},
	}
	for _, tc := range tests {
		if got := parseCPUMax([]byte(tc.in)); got != tc.want {
			t.Errorf("parseCPUMax(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestIOStatSumsDevices(t *testing.T) {
	data := "8:0 rbytes=100 wbytes=200 rios=1 wios=2 dbytes=0 dios=0\n" +
		"8:16 rbytes=1000 wbytes=2000 rios=1 wios=2 dbytes=0 dios=0\n" +
		"253:0 rbytes=5 wbytes=7\n" +
		"junk line\n" +
		"9:0 rbytes=x wbytes=1\n"
	r, w := parseIOStat([]byte(data))
	if r != 1105 || w != 2208 {
		t.Errorf("parseIOStat = %d, %d; want 1105, 2208", r, w)
	}

	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	f.cgFile(rel, "io.stat", "8:0 rbytes=100 wbytes=200\n8:16 rbytes=100 wbytes=200\n")
	s := f.sampler()
	tg := Target{ID: id1, HostNet: true}
	sampleOne(t, s, t0, tg)
	f.cgFile(rel, "io.stat", "8:0 rbytes=600 wbytes=200\n8:16 rbytes=100 wbytes=1200\n")
	m := sampleOne(t, s, t0.Add(2*time.Second), tg)
	approx(t, "DiskRead", m.DiskRead, 250)
	approx(t, "DiskWrite", m.DiskWrite, 500)
}

func TestNetDev(t *testing.T) {
	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	// Real kernels glue big counters to the colon; also include a short
	// line and a garbage line which must be skipped.
	f.procFile(9, "net/dev", netDev(
		"    lo: 5000 50 0 0 0 0 0 0 5000 50 0 0 0 0 0 0",
		"  eth0:1234 10 0 0 0 0 0 0 4321 20 0 0 0 0 0 0",
		"  eth1: 1000 10 0 0 0 0 0 0 2000 20 0 0 0 0 0 0",
		"  bad: 1 2 3",
		"garbage",
	))
	rx, tx, err := f.sampler().readNetDev(9)
	ok := err == nil
	if !ok || rx != 2234 || tx != 6321 {
		t.Errorf("readNetDev = %d, %d, %v; want 2234, 6321, true", rx, tx, ok)
	}

	// Rates through Sample.
	s := f.sampler()
	tg := Target{ID: id1, Pid: 9}
	m := sampleOne(t, s, t0, tg)
	if !m.NetOK || m.NetRx != 0 || m.NetTx != 0 {
		t.Errorf("first sample net: %+v", m)
	}
	f.procFile(9, "net/dev", netDev(
		"    lo: 99999 50 0 0 0 0 0 0 99999 50 0 0 0 0 0 0",
		"  eth0:2234 10 0 0 0 0 0 0 4321 20 0 0 0 0 0 0",
		"  eth1: 1000 10 0 0 0 0 0 0 2500 20 0 0 0 0 0 0",
	))
	m = sampleOne(t, s, t0.Add(500*time.Millisecond), tg)
	approx(t, "NetRx", m.NetRx, 2000)
	approx(t, "NetTx", m.NetTx, 1000)
}

func TestNetUnavailable(t *testing.T) {
	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	f.procFile(9, "net/dev", netDev(netLine("eth0", 100, 100)))

	s := f.sampler()
	hostNet := Target{ID: id1, Pid: 9, HostNet: true}
	sampleOne(t, s, t0, hostNet)
	f.procFile(9, "net/dev", netDev(netLine("eth0", 5000, 5000)))
	m := sampleOne(t, s, t0.Add(time.Second), hostNet)
	if m.NetOK || m.NetRx != 0 || m.NetTx != 0 {
		t.Errorf("HostNet: NetOK=%v rx=%v tx=%v", m.NetOK, m.NetRx, m.NetTx)
	}

	// Unreadable net/dev (no proc entry for this pid).
	m = sampleOne(t, f.sampler(), t0, Target{ID: id1, Pid: 12345})
	if !m.OK || m.NetOK {
		t.Errorf("missing net/dev: OK=%v NetOK=%v", m.OK, m.NetOK)
	}
}

func TestCounterReset(t *testing.T) {
	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	f.counters(rel, 5_000_000, 10, 10000, 10000)
	f.procFile(9, "net/dev", netDev(netLine("eth0", 10000, 10000)))
	s := f.sampler()
	tg := Target{ID: id1, Pid: 9}
	sampleOne(t, s, t0, tg)

	// Everything went backwards.
	f.counters(rel, 1000, 1, 10, 10)
	f.procFile(9, "net/dev", netDev(netLine("eth0", 10, 10)))
	m := sampleOne(t, s, t0.Add(time.Second), tg)
	if m.CPUPercent != 0 || m.Throttled != 0 || m.DiskRead != 0 || m.DiskWrite != 0 || m.NetRx != 0 || m.NetTx != 0 {
		t.Errorf("rates after reset: %+v", m)
	}

	// The reset sample is the new baseline.
	f.counters(rel, 1000+250_000, 2, 110, 210)
	f.procFile(9, "net/dev", netDev(netLine("eth0", 310, 410)))
	m = sampleOne(t, s, t0.Add(2*time.Second), tg)
	approx(t, "CPUPercent", m.CPUPercent, 25)
	if m.Throttled != 1 {
		t.Errorf("Throttled = %d, want 1", m.Throttled)
	}
	approx(t, "DiskRead", m.DiskRead, 100)
	approx(t, "DiskWrite", m.DiskWrite, 200)
	approx(t, "NetRx", m.NetRx, 300)
	approx(t, "NetTx", m.NetTx, 400)
}

func TestQuickResample(t *testing.T) {
	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	s := f.sampler()
	tg := Target{ID: id1, HostNet: true}

	f.counters(rel, 0, 0, 0, 0)
	sampleOne(t, s, t0, tg)

	// Within 100ms of the first sample: still a first sample.
	f.counters(rel, 50_000, 0, 0, 0)
	f.cgFile(rel, "pids.current", "2\n")
	m := sampleOne(t, s, t0.Add(50*time.Millisecond), tg)
	if m.HasRates || m.CPUPercent != 0 || m.Pids != 2 {
		t.Errorf("quick sample after first: %+v", m)
	}

	// Baseline must still be t0: 1 s of CPU over 1 s = 100%.
	f.counters(rel, 1_000_000, 4, 0, 0)
	m = sampleOne(t, s, t0.Add(time.Second), tg)
	approx(t, "CPUPercent", m.CPUPercent, 100)
	if m.Throttled != 4 {
		t.Errorf("Throttled = %d, want 4", m.Throttled)
	}

	// 99ms later, CPU counter jumped: previous rates, fresh absolutes.
	f.counters(rel, 9_000_000, 100, 0, 0)
	f.cgFile(rel, "pids.current", "3\n")
	m = sampleOne(t, s, t0.Add(time.Second+99*time.Millisecond), tg)
	if !m.HasRates || m.Pids != 3 || m.Throttled != 4 {
		t.Errorf("quick resample: %+v", m)
	}
	approx(t, "CPUPercent", m.CPUPercent, 100)

	// Clock going backwards is treated the same way.
	m = sampleOne(t, s, t0, tg)
	approx(t, "CPUPercent backwards clock", m.CPUPercent, 100)

	// Baseline is still t0+1s.
	m = sampleOne(t, s, t0.Add(2*time.Second), tg)
	approx(t, "CPUPercent", m.CPUPercent, 800)
	if m.Throttled != 96 {
		t.Errorf("Throttled = %d, want 96", m.Throttled)
	}

	// Exactly 100ms advances the baseline.
	f.counters(rel, 9_010_000, 100, 0, 0)
	m = sampleOne(t, s, t0.Add(2*time.Second+100*time.Millisecond), tg)
	approx(t, "CPUPercent at 100ms", m.CPUPercent, 10)
}

func TestStateDropped(t *testing.T) {
	f := newFakeTree(t)
	f.basic("docker/" + id1)
	f.basic("docker/" + id2)
	s := f.sampler()
	both := []Target{{ID: id1, HostNet: true}, {ID: id2, HostNet: true}}
	_, ms := s.Sample(t0, both)
	if len(ms) != 2 || !ms[id1].OK || !ms[id2].OK {
		t.Fatalf("got %+v", ms)
	}
	_, ms = s.Sample(t0.Add(time.Second), both[:1])
	if len(ms) != 1 || !ms[id1].HasRates {
		t.Fatalf("got %+v", ms)
	}
	if _, ok := s.containers[id2]; ok {
		t.Error("state for vanished target kept")
	}
	_, ms = s.Sample(t0.Add(2*time.Second), both)
	if ms[id2].HasRates {
		t.Error("returning target has rates, want first sample")
	}
	if !ms[id1].HasRates {
		t.Error("continuing target lost rates")
	}
}

func TestMissingAndGarbageFiles(t *testing.T) {
	f := newFakeTree(t)
	rel := "docker/" + id1
	if err := os.MkdirAll(f.cg(rel), 0o755); err != nil {
		t.Fatal(err)
	}
	s := f.sampler()
	tg := Target{ID: id1, HostNet: true}

	// Directory exists but neither cpu.stat nor memory.current.
	f.cgFile(rel, "pids.current", "3\n")
	if m := sampleOne(t, s, t0, tg); m.OK {
		t.Errorf("no cpu.stat and memory.current: got OK, %+v", m)
	}

	// Garbage everywhere: readable, so OK, but all zero.
	for _, name := range []string{"cpu.stat", "cpu.max", "memory.current", "memory.stat", "memory.max", "memory.events", "pids.current", "pids.max", "io.stat",
		"memory.peak", "memory.swap.current", "memory.swap.max", "cpu.pressure", "memory.pressure", "io.pressure"} {
		f.cgFile(rel, name, "\x00\xff garbage = = :: 99999999999999999999999\n\n  \n")
	}
	f.cgFile(rel, "cpu.max", "-5 abc\n")
	m := sampleOne(t, s, t0, tg)
	if want := (Metrics{OK: true}); m != want {
		t.Errorf("garbage: got %+v, want %+v", m, want)
	}
	m = sampleOne(t, s, t0.Add(time.Second), tg)
	if want := (Metrics{OK: true, HasRates: true}); m != want {
		t.Errorf("garbage second sample: got %+v, want %+v", m, want)
	}

	// Garbage /proc/PID/cgroup falls back to probing.
	f.procFile(5, "cgroup", "\x00\x01junk\n0::\n1:name=systemd:/x\n")
	if m := sampleOne(t, f.sampler(), t0, Target{ID: id1, Pid: 5, HostNet: true}); !m.OK {
		t.Error("garbage proc cgroup: probing fallback failed")
	}

	// Empty files.
	for _, name := range []string{"cpu.stat", "memory.current", "io.stat"} {
		f.cgFile(rel, name, "")
	}
	f.procFile(5, "net/dev", "")
	m = sampleOne(t, f.sampler(), t0, Target{ID: id1, Pid: 5})
	if want := (Metrics{OK: true, NetOK: true}); m != want {
		t.Errorf("empty files: got %+v, want %+v", m, want)
	}

	// Weird IDs must not escape the cgroup root.
	for _, bad := range []string{"", ".", "..", "../x", "a/b"} {
		if m := sampleOne(t, f.sampler(), t0, Target{ID: bad}); m.OK {
			t.Errorf("ID %q resolved", bad)
		}
	}
}

func TestDefaults(t *testing.T) {
	s := New(Config{})
	if s.cfg.CgroupRoot != "/sys/fs/cgroup" || s.cfg.ProcRoot != "/proc" {
		t.Errorf("defaults: %+v", s.cfg)
	}
}

func TestParseUint(t *testing.T) {
	tests := []struct {
		in   string
		want uint64
		ok   bool
	}{
		{"0", 0, true},
		{" 42\n", 42, true},
		{"18446744073709551615", math.MaxUint64, true},
		{"18446744073709551616", 0, false},
		{"max", 0, false},
		{"-1", 0, false},
		{"", 0, false},
		{"1 2", 0, false},
	}
	for _, tc := range tests {
		got, ok := parseUint([]byte(tc.in))
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseUint(%q) = %d, %v; want %d, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestTotals(t *testing.T) {
	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	f.counters(rel, 2_500_000, 0, 300, 400)
	f.procFile(9, "net/dev", netDev(netLine("lo", 7, 7), netLine("eth0", 100, 200), netLine("eth1", 1, 2)))
	s := f.sampler()
	tg := Target{ID: id1, Pid: 9}
	check := func(step string, m Metrics, cpu time.Duration, read, write, rx, tx uint64) {
		t.Helper()
		if m.CPUTime != cpu || m.DiskReadBytes != read || m.DiskWriteBytes != write || m.NetRxBytes != rx || m.NetTxBytes != tx {
			t.Errorf("%s: got %v %d %d %d %d, want %v %d %d %d %d", step,
				m.CPUTime, m.DiskReadBytes, m.DiskWriteBytes, m.NetRxBytes, m.NetTxBytes, cpu, read, write, rx, tx)
		}
	}
	m := sampleOne(t, s, t0, tg)
	if m.HasRates {
		t.Error("first sample has rates")
	}
	check("first sample", m, 2500*time.Millisecond, 300, 400, 101, 202)

	// Totals follow the counters, also within minInterval and after a reset.
	f.counters(rel, 3_000_000, 0, 500, 600)
	check("quick", sampleOne(t, s, at(50), tg), 3*time.Second, 500, 600, 101, 202)
	f.counters(rel, 1000, 0, 1, 2)
	f.procFile(9, "net/dev", netDev(netLine("eth0", 3, 4)))
	check("reset", sampleOne(t, s, at(1000), tg), time.Millisecond, 1, 2, 3, 4)

	m = sampleOne(t, s, at(2000), Target{ID: id1, Pid: 9, HostNet: true})
	check("host network", m, time.Millisecond, 1, 2, 0, 0)
}

func TestMemoryBreakdown(t *testing.T) {
	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	tg := Target{ID: id1, HostNet: true}
	known := func(n uint64) Value { return Value{n, true} }
	check := func(name string, want Memory) {
		t.Helper()
		if got := sampleOne(t, f.sampler(), t0, tg).Memory; got != want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}

	f.cgFile(rel, "memory.stat", "anon 500\nfile 300\nkernel 150\nkernel_stack 10\npagetables 20\nsock 0\nshmem 30\n"+
		"inactive_anon 1\nactive_anon 2\ninactive_file 90\nactive_file 180\nslab 100\n")
	f.cgFile(rel, "memory.peak", "2000\n")
	f.cgFile(rel, "memory.swap.current", "40\n")
	f.cgFile(rel, "memory.swap.max", "0\n")
	f.cgFile(rel, "memory.events", "low 1\nhigh 2\nmax 3\noom 4\noom_kill 5\noom_group_kill 6\n")
	want := Memory{
		Current: known(1000), Peak: known(2000), Anon: known(500), File: known(300),
		ActiveFile: known(180), InactiveFile: known(90), Shmem: known(30), Kernel: known(150), Sock: known(0),
		Swap: known(40), SwapLimit: known(0),
		Events: MemoryEvents{Low: known(1), High: known(2), Max: known(3), OOM: known(4), OOMKill: known(5)},
	}
	check("all", want)

	f.cgFile(rel, "memory.swap.max", "max\n")
	want.SwapLimit = known(NoLimit)
	check("unlimited swap", want)

	// An older kernel: no kernel total, peak or swap files.
	f.cgFile(rel, "memory.stat", "anon 500\nkernel_stack 10\npagetables 20\npercpu 5\nslab 100\nslab_reclaimable 60\n")
	for _, name := range []string{"memory.peak", "memory.swap.current", "memory.swap.max", "memory.events"} {
		if err := os.Remove(filepath.Join(f.cg(rel), name)); err != nil {
			t.Fatal(err)
		}
	}
	check("old kernel", Memory{Current: known(1000), Anon: known(500), Kernel: known(135)})
}

func TestPressure(t *testing.T) {
	const some = "some avg10=12.34 avg60=8.10 avg300=2.00 total=12345\n"
	const full = "full avg10=1.50 avg60=0.00 avg300=0.25 total=678\n"
	someStall := Stall{OK: true, Avg10: 12.34, Avg60: 8.1, Avg300: 2, TotalUsec: 12345}
	fullStall := Stall{OK: true, Avg10: 1.5, Avg300: 0.25, TotalUsec: 678}
	for name, tc := range map[string]struct {
		data string
		want Pressure
	}{
		"both":          {some + full, Pressure{someStall, fullStall}},
		"no full":       {some, Pressure{Some: someStall}},
		"empty":         {"", Pressure{}},
		"garbage":       {"\x00\xff some= avg10\nsome\nfull avg10=x avg60=1 avg300=1 total=1\n", Pressure{}},
		"missing field": {"some avg10=1.00 avg60=1.00 total=5\n" + full, Pressure{Full: fullStall}},
		"not a percentage": {"some avg10=NaN avg60=0.00 avg300=0.00 total=1\n" +
			"full avg10=-1 avg60=0.00 avg300=0.00 total=1\n", Pressure{}},
	} {
		if got := parsePressure([]byte(tc.data)); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
	}

	f := newFakeTree(t)
	rel := "docker/" + id1
	f.basic(rel)
	tg := Target{ID: id1, HostNet: true}
	if m := sampleOne(t, f.sampler(), t0, tg); !m.OK || m.PSI != (PSI{}) {
		t.Errorf("no pressure files: %+v", m)
	}
	f.cgFile(rel, "cpu.pressure", some)
	f.cgFile(rel, "io.pressure", some+full)
	// A directory opens but does not read, like a pressure file with PSI off.
	if err := os.Mkdir(filepath.Join(f.cg(rel), "memory.pressure"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := sampleOne(t, f.sampler(), t0, tg)
	if want := (PSI{CPU: Pressure{Some: someStall}, IO: Pressure{someStall, fullStall}}); m.PSI != want {
		t.Errorf("got %+v, want %+v", m.PSI, want)
	}
	approx(t, "Highest", m.PSI.Highest(), 12.34)
}
