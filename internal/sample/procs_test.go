package sample

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const procsRel = "docker/" + id1

var procsTarget = Target{ID: id1}

// fakeProc holds the variable fields of a fake /proc/PID/stat.
type fakeProc struct {
	comm         string
	utime, stime uint64
	start        uint64
}

func (f *fakeTree) stat(pid int, p fakeProc) {
	f.t.Helper()
	if p.comm == "" {
		p.comm = "app"
	}
	// Unused fields hold distinct values so that an off-by-one shows.
	f.procFile(pid, "stat", fmt.Sprintf(
		"%d (%s) S 77 105 106 107 108 109 110 111 112 113 %d %d 116 117 118 119 3 121 %d 123 25 125 126\n",
		pid, p.comm, p.utime, p.stime, p.start))
}

func (f *fakeTree) io(pid int, read, write uint64) {
	f.t.Helper()
	f.procFile(pid, "io", fmt.Sprintf(
		"rchar: 1\nwchar: 2\nsyscr: 3\nsyscw: 4\nread_bytes: %d\nwrite_bytes: %d\ncancelled_write_bytes: 5\n",
		read, write))
}

// pids writes the cgroup.procs of a cgroup.
func (f *fakeTree) pids(rel string, pids ...int) {
	f.t.Helper()
	var b strings.Builder
	for _, p := range pids {
		fmt.Fprintln(&b, p)
	}
	f.cgFile(rel, "cgroup.procs", b.String())
}

func listProcs(t *testing.T, s *Sampler, now time.Time, tg Target) []Process {
	t.Helper()
	ps, ok := s.Processes(now, tg)
	if !ok {
		t.Fatal("cgroup not found")
	}
	return ps
}

func oneProc(t *testing.T, s *Sampler, now time.Time) Process {
	t.Helper()
	ps := listProcs(t, s, now, procsTarget)
	if len(ps) != 1 {
		t.Fatalf("got %d processes, want 1: %+v", len(ps), ps)
	}
	return ps[0]
}

func wantPids(t *testing.T, ps []Process, want ...int) {
	t.Helper()
	var got []int
	for _, p := range ps {
		got = append(got, p.Pid)
	}
	if !slices.Equal(got, want) {
		t.Errorf("pids = %v, want %v", got, want)
	}
}

func checkRates(t *testing.T, p Process, has bool, cpu, read, write float64) {
	t.Helper()
	if p.HasRates != has {
		t.Errorf("HasRates = %v, want %v", p.HasRates, has)
	}
	approx(t, "CPUPercent", p.CPUPercent, cpu)
	approx(t, "ReadRate", p.ReadRate, read)
	approx(t, "WriteRate", p.WriteRate, write)
}

func TestProcessFields(t *testing.T) {
	f := newFakeTree(t)
	f.pids(procsRel, 100)
	f.stat(100, fakeProc{comm: "nginx", utime: 5, stime: 6, start: 1000})
	f.procFile(100, "status", "Name:\tnginx\nUid:\t1000\t1001\t1002\t1003\nGid:\t1\t2\t3\t4\nNSpid:\t100\t1\n")
	f.procFile(100, "cmdline", "nginx\x00-g\x00daemon off;\x00")
	f.io(100, 10, 20)

	got := oneProc(t, f.sampler(), t0)
	want := Process{
		Pid: 100, NSPid: 1, PPid: 77, UID: 1001, State: 'S',
		Comm: "nginx", Cmdline: "nginx -g daemon off;",
		Threads: 3, RSS: 25 * uint64(os.Getpagesize()), IOOK: true,
		StartTime: 1000, CPUTimeOK: true, CPUTime: 110 * time.Millisecond, ReadBytes: 10, WriteBytes: 20,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestProcessComm(t *testing.T) {
	for _, comm := range []string{"tmux: server (1)", "(sd-pam)", ") R 1 (", "a\nb", "()"} {
		f := newFakeTree(t)
		f.pids(procsRel, 100)
		f.stat(100, fakeProc{comm: comm})
		p := oneProc(t, f.sampler(), t0)
		if p.Comm != comm || p.State != 'S' || p.PPid != 77 || p.Threads != 3 {
			t.Errorf("comm %q: got %+v", comm, p)
		}
	}
}

func TestProcessesNestedCgroups(t *testing.T) {
	f := newFakeTree(t)
	f.pids(procsRel, 300, 20)
	f.pids(procsRel+"/init.scope", 100, 20)
	f.pids(procsRel+"/system.slice/a.service", 7, 300)
	f.pids("docker/"+id2, 999)
	// Neither 0 (outside our PID namespace) nor garbage is a process.
	f.cgFile(procsRel+"/odd", "cgroup.procs", "0\nxyz\n-4\n99999999999999999999\n\n8")
	for _, pid := range []int{0, 7, 8, 20, 100, 300, 999} {
		f.stat(pid, fakeProc{})
	}
	wantPids(t, listProcs(t, f.sampler(), t0, procsTarget), 7, 8, 20, 100, 300)
}

func TestProcessStatus(t *testing.T) {
	tests := []struct {
		name, status string
		uid, nsPid   int
	}{
		{"one namespace", "Uid:\t0\t0\t0\t0\nNSpid:\t100\n", 0, 100},
		{"two namespaces", "Uid:\t0\t33\t0\t0\nNSpid:\t100\t12\n", 33, 12},
		{"three namespaces", "Uid:\t5\t6\t7\t8\nNSpid:\t100\t12\t3\n", 6, 3},
		{"no NSpid", "Uid:\t5\t6\t7\t8\n", 6, 0},
		{"no Uid", "NSpid:\t100\t4\n", -1, 4},
		{"garbage", "Uid:\tx\ty\nNSpid:\tz\n", -1, 0},
		{"short lines", "Uid:\nNSpid:", -1, 0},
		{"unreadable", "", -1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeTree(t)
			f.pids(procsRel, 100)
			f.stat(100, fakeProc{})
			if tt.name != "unreadable" {
				f.procFile(100, "status", tt.status)
			}
			p := oneProc(t, f.sampler(), t0)
			if p.UID != tt.uid || p.NSPid != tt.nsPid {
				t.Errorf("UID, NSPid = %d, %d, want %d, %d", p.UID, p.NSPid, tt.uid, tt.nsPid)
			}
		})
	}
}

func TestProcessCmdline(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"args", "sh\x00-c\x00echo hi\x00", "sh -c echo hi"},
		{"no trailing NUL", "a\x00b", "a b"},
		{"trailing NULs", "postgres: writer\x00\x00\x00\x00", "postgres: writer"},
		{"empty", "", ""},
		{"only NULs", "\x00\x00", ""},
		{"at the cap", strings.Repeat("x", 4096) + "\x00", strings.Repeat("x", 4096)},
		{"over the cap", "ab\x00" + strings.Repeat("x", 9000), "ab " + strings.Repeat("x", 4093)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeTree(t)
			f.pids(procsRel, 100)
			f.stat(100, fakeProc{})
			f.procFile(100, "cmdline", tt.in)
			if got := oneProc(t, f.sampler(), t0).Cmdline; got != tt.want {
				t.Errorf("got %q (%d bytes), want %q", got, len(got), tt.want)
			}
		})
	}
}

func TestProcessRates(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.pids(procsRel, 100)
	f.stat(100, fakeProc{utime: 1000, stime: 500, start: 9})
	f.io(100, 1000, 5000)
	checkRates(t, oneProc(t, s, t0), false, 0, 0, 0)

	// 200+100 ticks are 3 CPU seconds, in 2 seconds.
	f.stat(100, fakeProc{utime: 1200, stime: 600, start: 9})
	f.io(100, 5000, 5500)
	checkRates(t, oneProc(t, s, t0.Add(2*time.Second)), true, 150, 2000, 250)

	// The baseline advanced; nothing happened since.
	checkRates(t, oneProc(t, s, t0.Add(3*time.Second)), true, 0, 0, 0)
}

func TestProcessIOAvailability(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.pids(procsRel, 100)
	f.stat(100, fakeProc{})
	check := func(sec int, ok bool, read, write float64) {
		t.Helper()
		p := oneProc(t, s, t0.Add(time.Duration(sec)*time.Second))
		if p.IOOK != ok {
			t.Errorf("at %ds: IOOK = %v, want %v", sec, p.IOOK, ok)
		}
		checkRates(t, p, sec > 0, 0, read, write)
	}
	check(0, false, 0, 0)
	// Becoming readable must not count the whole history as one interval.
	f.io(100, 1<<30, 1<<30)
	check(1, true, 0, 0)
	f.io(100, 1<<30+100, 1<<30+200)
	check(2, true, 100, 200)
	if err := os.Remove(filepath.Join(f.proc, "100", "io")); err != nil {
		t.Fatal(err)
	}
	check(3, false, 0, 0)
	f.procFile(100, "io", "garbage\nread_bytes: x\n")
	check(4, false, 0, 0)
}

func TestProcessRecycledPid(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.pids(procsRel, 100)
	f.stat(100, fakeProc{utime: 10, start: 1})
	oneProc(t, s, t0)
	f.stat(100, fakeProc{utime: 500, start: 2})
	checkRates(t, oneProc(t, s, t0.Add(time.Second)), false, 0, 0, 0)
	f.stat(100, fakeProc{utime: 550, start: 2})
	checkRates(t, oneProc(t, s, t0.Add(2*time.Second)), true, 50, 0, 0)
}

func TestProcessesSwitchContainer(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	// The same PID in both, so only the container ID tells them apart.
	f.pids(procsRel, 100)
	f.pids("docker/"+id2, 100)
	f.stat(100, fakeProc{})
	for i, step := range []struct {
		id  string
		has bool
	}{{id1, false}, {id1, true}, {id2, false}, {id2, true}, {id1, false}} {
		ps := listProcs(t, s, t0.Add(time.Duration(i)*time.Second), Target{ID: step.id})
		if len(ps) != 1 || ps[0].HasRates != step.has {
			t.Errorf("step %d: got %+v, want HasRates %v", i, ps, step.has)
		}
	}
}

func TestProcessesQuickResample(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.pids(procsRel, 100)
	f.stat(100, fakeProc{utime: 0})
	f.io(100, 0, 0)
	oneProc(t, s, t0)
	checkRates(t, oneProc(t, s, at(99)), false, 0, 0, 0)

	f.stat(100, fakeProc{utime: 50})
	f.io(100, 1000, 2000)
	checkRates(t, oneProc(t, s, at(1000)), true, 50, 1000, 2000)

	// Fresh absolute values, old rates; also when time goes backwards.
	f.stat(100, fakeProc{comm: "renamed", utime: 80})
	f.io(100, 5000, 5000)
	for _, now := range []time.Time{at(1000), at(1099), at(500)} {
		p := oneProc(t, s, now)
		checkRates(t, p, true, 50, 1000, 2000)
		if p.Comm != "renamed" {
			t.Errorf("Comm = %q, want the fresh value", p.Comm)
		}
	}

	// A process that first shows up in a quick call gets its own baseline.
	f.pids(procsRel, 100, 200)
	f.stat(200, fakeProc{utime: 100})
	ps := listProcs(t, s, at(1050), procsTarget)
	wantPids(t, ps, 100, 200)
	checkRates(t, ps[0], true, 50, 1000, 2000)
	checkRates(t, ps[1], false, 0, 0, 0)

	// Exactly 100ms after the baseline: 30 ticks in 0.1s.
	ps = listProcs(t, s, at(1100), procsTarget)
	checkRates(t, ps[0], true, 300, 40000, 30000)
	checkRates(t, ps[1], false, 0, 0, 0)

	f.stat(200, fakeProc{utime: 110})
	ps = listProcs(t, s, at(1250), procsTarget)
	checkRates(t, ps[1], true, 50, 0, 0) // 10 ticks in 200ms
}

func TestProcessVanished(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.pids(procsRel, 100, 101)
	f.stat(100, fakeProc{})
	f.stat(101, fakeProc{})
	wantPids(t, listProcs(t, s, t0, procsTarget), 100, 101)

	// Still listed, but gone from /proc.
	if err := os.RemoveAll(filepath.Join(f.proc, "101")); err != nil {
		t.Fatal(err)
	}
	wantPids(t, listProcs(t, s, t0.Add(time.Second), procsTarget), 100)
	if n := len(s.procs.procs); n != 1 {
		t.Errorf("state kept for %d processes, want 1", n)
	}

	f.pids(procsRel)
	wantPids(t, listProcs(t, s, t0.Add(2*time.Second), procsTarget))
	if n := len(s.procs.procs); n != 0 {
		t.Errorf("state kept for %d processes, want 0", n)
	}
}

func TestProcessCounterBackwards(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.pids(procsRel, 100)
	f.stat(100, fakeProc{utime: 100})
	f.io(100, 1000, 1000)
	oneProc(t, s, t0)
	f.stat(100, fakeProc{utime: 50})
	f.io(100, 500, 1300)
	checkRates(t, oneProc(t, s, t0.Add(time.Second)), true, 0, 0, 300)
	f.stat(100, fakeProc{utime: 60})
	f.io(100, 600, 1200)
	checkRates(t, oneProc(t, s, t0.Add(2*time.Second)), true, 10, 100, 0)
}

func TestProcessesCgroupLookup(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	if ps, ok := s.Processes(t0, procsTarget); ok || ps != nil {
		t.Errorf("missing cgroup: got %v, %v", ps, ok)
	}

	// The directory found by Sample is used without resolving again.
	const custom = "custom/" + id1
	tg := Target{ID: id1, Pid: 100}
	f.basic(custom)
	f.pids(custom, 100)
	f.stat(100, fakeProc{})
	f.setPidCgroup(100, "/"+custom)
	sampleOne(t, s, t0, tg)
	if err := os.Remove(filepath.Join(f.proc, "100", "cgroup")); err != nil {
		t.Fatal(err)
	}
	wantPids(t, listProcs(t, s, t0, tg), 100)

	// When that directory is gone, the container is looked up again.
	if err := os.RemoveAll(f.cg(custom)); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Processes(t0, tg); ok {
		t.Error("removed cgroup: ok = true")
	}
	f.pids(procsRel, 100)
	wantPids(t, listProcs(t, s, t0, tg), 100)
}

func TestProcessGarbageStat(t *testing.T) {
	f := newFakeTree(t)
	bad := []string{
		"", "\n", "garbage", "100", "100 (", "100 )(", "100 (x", "100 (x)", "100 (x) S",
		"100 (x) S 1 2 3",
		"100 (x) S a b c d e f g h i j k l m n o p q r s t u v w",
		"100 (x) SS 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1 1",
		"\x00\xff)\x00(\xff",
	}
	pids := []int{50}
	f.stat(50, fakeProc{})
	for i, content := range bad {
		pids = append(pids, 100+i)
		f.procFile(100+i, "stat", content)
	}
	f.pids(procsRel, pids...)
	wantPids(t, listProcs(t, f.sampler(), t0, procsTarget), 50)
}

// TestProcessesReal reads the live kernel files of the test process.
func TestProcessesReal(t *testing.T) {
	const root = "/sys/fs/cgroup"
	data, err := os.ReadFile(filepath.Join(root, "cgroup.procs"))
	if err != nil {
		t.Skip(err)
	}
	pid := os.Getpid()
	if !bytes.Contains([]byte("\n"+string(data)), []byte("\n"+strconv.Itoa(pid)+"\n")) {
		t.Skipf("pid %d is not in the root cgroup", pid)
	}

	s := New(Config{})
	now := time.Now()
	find := func(now time.Time) Process {
		t.Helper()
		for _, p := range s.processesIn(now, root) {
			if p.Pid == pid {
				return p
			}
		}
		t.Fatalf("own pid %d not listed", pid)
		return Process{}
	}
	p := find(now)
	t.Logf("%+v", p)
	if p.Comm == "" || !strings.Contains(p.Cmdline, ".test") || p.Threads < 1 || p.RSS == 0 ||
		p.UID != os.Geteuid() || p.NSPid <= 0 || p.PPid != os.Getppid() || p.HasRates {
		t.Errorf("unexpected values: %+v", p)
	}
	if p = find(now.Add(time.Second)); !p.HasRates {
		t.Error("no rates on the second call")
	}
}

func TestProcessTotals(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.pids(procsRel, 100, 101)
	f.stat(100, fakeProc{utime: 1000, stime: 234, start: 9})
	f.io(100, 1000, 5000)
	f.stat(101, fakeProc{utime: 1, start: 10})
	ps := listProcs(t, s, t0, procsTarget)
	p, q := ps[0], ps[1]
	if p.HasRates || !p.CPUTimeOK || p.CPUTime != 12340*time.Millisecond || p.ReadBytes != 1000 || p.WriteBytes != 5000 || p.StartTime != 9 {
		t.Errorf("first sight: %+v", p)
	}
	// Without /proc/PID/io the byte totals are not valid.
	if !q.CPUTimeOK || q.CPUTime != 10*time.Millisecond || q.IOOK || q.ReadBytes != 0 || q.WriteBytes != 0 {
		t.Errorf("no io: %+v", q)
	}
	f.stat(100, fakeProc{utime: 1100, stime: 234, start: 9})
	f.io(100, 1500, 5000)
	if p := listProcs(t, s, at(1000), procsTarget)[0]; p.CPUTime != 13340*time.Millisecond || p.ReadBytes != 1500 {
		t.Errorf("second sight: %+v", p)
	}
}

func TestProcessThreads(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	f.pids(procsRel, 100, 200)
	f.stat(100, fakeProc{comm: "app", utime: 100})
	f.stat(200, fakeProc{comm: "one"})
	task := func(tid int, comm string, utime uint64) {
		f.procFile(100, fmt.Sprintf("task/%d/stat", tid), fmt.Sprintf(
			"%d (%s) R 77 105 106 107 108 109 110 111 112 113 %d 0 116 117 118 119 3 121 5 123 25 125 126\n", tid, comm, utime))
	}
	task(100, "app", 10)
	task(102, "worker 2", 50)
	task(101, "worker (1)", 40)
	f.procFile(100, "task/junk/stat", "x")
	threads := procsTarget
	threads.Threads = true

	if ps := listProcs(t, s, t0, procsTarget); len(ps) != 2 || ps[0].Tasks != nil {
		t.Fatalf("threads unasked: %+v", ps)
	}
	ps := listProcs(t, s, t0, threads)
	if len(ps) != 2 || len(ps[0].Tasks) != 3 || ps[1].Tasks != nil {
		t.Fatalf("got %+v", ps)
	}
	task(101, "worker (1)", 140) // one core for a second
	ps = listProcs(t, s, t0.Add(time.Second), threads)
	var got []string
	for _, th := range ps[0].Tasks {
		if !th.Thread || th.PPid != 100 || th.RSS != 0 || th.Threads != 0 || !th.HasRates || !th.CPUTimeOK {
			t.Errorf("thread %+v", th)
		}
		got = append(got, fmt.Sprintf("%d %s %c %.0f", th.Pid, th.Comm, th.State, th.CPUPercent))
	}
	if want := []string{"100 app R 0", "101 worker (1) R 100", "102 worker 2 R 0"}; !slices.Equal(got, want) {
		t.Errorf("threads: %q, want %q", got, want)
	}
	if ps[0].Tasks[1].CPUTime != 1400*time.Millisecond {
		t.Errorf("CPU time %v", ps[0].Tasks[1].CPUTime)
	}
}
