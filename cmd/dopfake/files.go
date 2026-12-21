package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// tree knows where the fake cgroup and /proc trees live.
type tree struct {
	cgroup, proc string
}

// cgroupPath is the container's cgroup as /proc/PID/cgroup shows it.
func (c *container) cgroupPath() string {
	if c.Cgroupfs {
		return "/docker/" + c.ID
	}
	return "/system.slice/docker-" + c.ID + ".scope"
}

// writeFile replaces path atomically, so readers never see partial content.
func writeFile(path string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// writeAll writes every running container's files and the host files.
func (t tree) writeAll(s *sim) error {
	for _, c := range s.containers {
		if c.State != "running" {
			continue
		}
		if err := t.writeContainer(c); err != nil {
			return err
		}
	}
	return t.writeHost(&s.host)
}

// remove deletes the files of a container that stopped while having pid.
func (t tree) remove(st stopped) error {
	if err := os.RemoveAll(filepath.Join(t.cgroup, st.c.cgroupPath())); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(t.proc, strconv.Itoa(st.pid)))
}

func (t tree) writeContainer(c *container) error {
	pidDir := filepath.Join(t.proc, strconv.Itoa(c.Pid))
	cgDir := filepath.Join(t.cgroup, c.cgroupPath())
	if err := os.MkdirAll(filepath.Join(pidDir, "net"), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(cgDir, 0o755); err != nil {
		return err
	}
	files := map[string][]byte{
		filepath.Join(pidDir, "cgroup"):  []byte("0::" + c.cgroupPath() + "\n"),
		filepath.Join(pidDir, "net/dev"): netDev(c),
		filepath.Join(cgDir, "cpu.stat"): cpuStat(c),
		filepath.Join(cgDir, "cpu.max"): []byte(limit(c.CPULimit*cfsPeriod) +
			" " + strconv.Itoa(cfsPeriod) + "\n"),
		filepath.Join(cgDir, "memory.max"):    []byte(limit(c.MemLimit) + "\n"),
		filepath.Join(cgDir, "pids.max"):      []byte(limit(float64(c.PidsLimit)) + "\n"),
		filepath.Join(cgDir, "pids.current"):  fmt.Appendf(nil, "%d\n", c.PidsNow),
		filepath.Join(cgDir, "memory.events"): memEvents(c),
		filepath.Join(cgDir, "io.stat"):       ioStat(c),
	}
	cur, stat := memory(c)
	files[filepath.Join(cgDir, "memory.current")] = cur
	files[filepath.Join(cgDir, "memory.stat")] = stat
	for path, data := range files {
		if err := writeFile(path, data); err != nil {
			return err
		}
	}
	return nil
}

// limit formats a cgroup limit value, where 0 means unlimited.
func limit(v float64) string {
	if v <= 0 {
		return "max"
	}
	return strconv.FormatUint(uint64(v), 10)
}

func cpuStat(c *container) []byte {
	k := c.c
	user, sys := uint64(k.UserUsec), uint64(k.SystemUsec)
	return fmt.Appendf(nil,
		"usage_usec %d\nuser_usec %d\nsystem_usec %d\nnr_periods %d\nnr_throttled %d\nthrottled_usec %d\n",
		user+sys, user, sys, uint64(k.NrPeriods), uint64(k.NrThrottled), uint64(k.ThrottledUsec))
}

// memory returns memory.current and memory.stat. MemNow is the working set,
// which dop computes as memory.current minus inactive_file; 40% of the page
// cache is inactive.
func memory(c *container) (current, stat []byte) {
	file := uint64(c.MemFile)
	inactive := file * 4 / 10
	active := file - inactive
	anon := uint64(c.MemNow) - active
	current = fmt.Appendf(nil, "%d\n", anon+file)
	stat = fmt.Appendf(nil,
		"anon %d\nfile %d\nshmem 0\nactive_anon %d\ninactive_anon %d\nactive_file %d\ninactive_file %d\n",
		anon, file, anon/2, anon-anon/2, active, inactive)
	return current, stat
}

func memEvents(c *container) []byte {
	return fmt.Appendf(nil, "low 0\nhigh 0\nmax %d\noom %d\noom_kill %d\noom_group_kill 0\n",
		c.MemMaxEvents, c.OOMKills, c.OOMKills)
}

func ioStat(c *container) []byte {
	k := c.c
	var b bytes.Buffer
	// Most traffic goes to the main disk; a sliver to a second one.
	fmt.Fprintf(&b, "8:0 rbytes=%d wbytes=%d rios=%d wios=%d dbytes=0 dios=0\n",
		uint64(k.RBytes*0.95), uint64(k.WBytes*0.95), uint64(k.RIOs*0.95), uint64(k.WIOs*0.95))
	if k.RBytes+k.WBytes > 0 {
		fmt.Fprintf(&b, "259:0 rbytes=%d wbytes=%d rios=%d wios=%d dbytes=0 dios=0\n",
			uint64(k.RBytes*0.05), uint64(k.WBytes*0.05), uint64(k.RIOs*0.05), uint64(k.WIOs*0.05))
	}
	return b.Bytes()
}

func netDev(c *container) []byte {
	k := c.c
	var b bytes.Buffer
	b.WriteString("Inter-|   Receive                                                |  Transmit\n")
	b.WriteString(" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n")
	row := func(name string, rx, rxp, tx, txp float64) {
		fmt.Fprintf(&b, "%6s: %8d %7d    0    0    0     0          0         0 %8d %7d    0    0    0     0       0          0\n",
			name, uint64(rx), uint64(rxp), uint64(tx), uint64(txp))
	}
	row("lo", k.LoBytes, k.LoPk, k.LoBytes, k.LoPk)
	row("eth0", k.RxBytes, k.RxPk, k.TxBytes, k.TxPk)
	return b.Bytes()
}

func (t tree) writeHost(h *host) error {
	var b bytes.Buffer
	var sum [8]float64
	for _, p := range h.cpu {
		for j, v := range p {
			sum[j] += v
		}
	}
	line := func(name string, p [8]float64) {
		fmt.Fprintf(&b, "%s %d %d %d %d %d %d %d %d 0 0\n", name,
			uint64(p[0]), uint64(p[1]), uint64(p[2]), uint64(p[3]),
			uint64(p[4]), uint64(p[5]), uint64(p[6]), uint64(p[7]))
	}
	line("cpu ", sum)
	for i, p := range h.cpu {
		line("cpu"+strconv.Itoa(i), p)
	}
	b.WriteString("intr 0\nctxt 0\nbtime 0\nprocesses 0\nprocs_running 1\nprocs_blocked 0\n")
	if err := writeFile(filepath.Join(t.proc, "stat"), b.Bytes()); err != nil {
		return err
	}

	total := uint64(hostMemTotal)
	used := uint64(h.MemUsed)
	avail := total - used
	free := avail - min(avail, hostPageCache)
	mem := fmt.Appendf(nil, "MemTotal:       %8d kB\nMemFree:        %8d kB\nMemAvailable:   %8d kB\nBuffers:        %8d kB\nCached:         %8d kB\n",
		total/kib, free/kib, avail/kib, 120*mib/kib, hostPageCache/kib)
	return writeFile(filepath.Join(t.proc, "meminfo"), mem)
}
