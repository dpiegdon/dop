package sample

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func procStat(user, nice, system, idle, iowait, irq, softirq, steal uint64, cpus int) string {
	s := fmt.Sprintf("cpu  %d %d %d %d %d %d %d %d 77 88\n", user, nice, system, idle, iowait, irq, softirq, steal)
	for i := range cpus {
		s += fmt.Sprintf("cpu%d 1 2 3 4 5 6 7 8 0 0\n", i)
	}
	return s + "intr 12345 0 0\nctxt 999\nbtime 1700000000\nprocesses 100\n"
}

func TestHost(t *testing.T) {
	f := newFakeTree(t)
	stat := filepath.Join(f.proc, "stat")
	f.write(stat, procStat(100, 0, 100, 700, 100, 0, 0, 0, 4))
	f.write(filepath.Join(f.proc, "meminfo"),
		"MemTotal:       16000000 kB\nMemFree:         1000000 kB\nMemAvailable:    6000000 kB\nBuffers:  1 kB\n")

	s := f.sampler()
	h, _ := s.Sample(t0, nil)
	want := Host{CPUs: 4, MemTotal: 16000000 * 1024, MemUsed: 10000000 * 1024}
	if h != want {
		t.Fatalf("first host sample\n got %+v\nwant %+v", h, want)
	}

	// +1000 ticks total, of which 400 idle and 200 iowait: 40% busy of 4 CPUs.
	f.write(stat, procStat(200, 50, 200, 1100, 300, 50, 50, 50, 4))
	h, _ = s.Sample(t0.Add(time.Second), nil)
	approx(t, "host CPUPercent", h.CPUPercent, 160)

	// A quick re-sample keeps the previous value and baseline.
	f.write(stat, procStat(1200, 50, 200, 1100, 300, 50, 50, 50, 4))
	h, _ = s.Sample(t0.Add(time.Second+10*time.Millisecond), nil)
	approx(t, "host CPUPercent quick", h.CPUPercent, 160)
	h, _ = s.Sample(t0.Add(2*time.Second), nil)
	approx(t, "host CPUPercent all busy", h.CPUPercent, 400)

	// No change at all: zero, not NaN.
	h, _ = s.Sample(t0.Add(3*time.Second), nil)
	approx(t, "host CPUPercent idle", h.CPUPercent, 0)

	// Counters went backwards.
	f.write(stat, procStat(1, 0, 0, 1, 0, 0, 0, 0, 4))
	h, _ = s.Sample(t0.Add(4*time.Second), nil)
	approx(t, "host CPUPercent reset", h.CPUPercent, 0)
}

func TestHostMissingAndGarbage(t *testing.T) {
	f := newFakeTree(t)
	s := f.sampler()
	if h, _ := s.Sample(t0, nil); h != (Host{}) {
		t.Errorf("missing files: %+v", h)
	}

	f.write(filepath.Join(f.proc, "stat"), "cpu  a b c\ncpuX 1\ncpu0 1 2 3 4\n\x00\xff\n")
	f.write(filepath.Join(f.proc, "meminfo"), "MemTotal: lots kB\nMemAvailable:\n")
	h, _ := s.Sample(t0, nil)
	if h != (Host{CPUs: 1}) {
		t.Errorf("garbage files: %+v", h)
	}
	h, _ = s.Sample(t0.Add(time.Second), nil)
	if h != (Host{CPUs: 1}) {
		t.Errorf("garbage files second sample: %+v", h)
	}

	// MemAvailable larger than MemTotal must not wrap.
	f.write(filepath.Join(f.proc, "meminfo"), "MemTotal: 100 kB\nMemAvailable: 200 kB\n")
	h, _ = s.Sample(t0.Add(2*time.Second), nil)
	if h.MemTotal != 102400 || h.MemUsed != 0 {
		t.Errorf("avail > total: %+v", h)
	}
}
