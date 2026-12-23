package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// tree holds the roots of the fake cgroup and /proc trees.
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
		if err := t.writeContainer(c, s.boot); err != nil {
			return err
		}
	}
	if err := t.writeHostNet(s); err != nil {
		return err
	}
	return t.writeHost(&s.host)
}

// remove deletes the files of a stopped container.
func (t tree) remove(st stopped) error {
	if err := os.RemoveAll(filepath.Join(t.cgroup, st.c.cgroupPath())); err != nil {
		return err
	}
	for _, pid := range st.pids {
		if err := os.RemoveAll(filepath.Join(t.proc, strconv.Itoa(pid))); err != nil {
			return err
		}
	}
	return nil
}

func (t tree) writeContainer(c *container, boot time.Time) error {
	pidDir := filepath.Join(t.proc, strconv.Itoa(c.Pid))
	cgDir := filepath.Join(t.cgroup, c.cgroupPath())
	for _, dir := range []string{filepath.Join(pidDir, "net"), filepath.Join(pidDir, "root/etc"), cgDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	// Processes first, so that cgroup.procs only lists existing ones.
	for _, p := range c.processes(boot) {
		if err := t.writeProcess(p); err != nil {
			return err
		}
	}
	files := map[string][]byte{
		filepath.Join(pidDir, "cgroup"):          []byte("0::" + c.cgroupPath() + "\n"),
		filepath.Join(pidDir, "net/dev"):         netDev(c.interfaces()),
		filepath.Join(pidDir, "root/etc/passwd"): []byte(passwd),
		filepath.Join(cgDir, "cpu.stat"):         cpuStat(c),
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
	files[filepath.Join(cgDir, "memory.peak")] = fmt.Appendf(nil, "%d\n", c.memPeak())
	swap, swapMax := c.swap()
	files[filepath.Join(cgDir, "memory.swap.current")] = fmt.Appendf(nil, "%d\n", swap)
	files[filepath.Join(cgDir, "memory.swap.max")] = []byte(limit(swapMax) + "\n")
	for i, name := range pressureFiles {
		files[filepath.Join(cgDir, name)] = c.psi[i].file()
	}
	pids := c.pids()
	if c.NestProcs {
		nested := filepath.Join(cgDir, "workers")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			return err
		}
		files[filepath.Join(nested, "cgroup.procs")] = cgroupProcs(pids[1:])
		pids = pids[:1]
	}
	files[filepath.Join(cgDir, "cgroup.procs")] = cgroupProcs(pids)
	if len(c.Nets) > 1 {
		for i, ep := range c.endpoints() {
			dir := filepath.Join(pidDir, "root/sys/class/net", "eth"+strconv.Itoa(i))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			files[filepath.Join(dir, "address")] = []byte(ep.MAC + "\n")
		}
	}
	for path, data := range files {
		if err := writeFile(path, data); err != nil {
			return err
		}
	}
	return nil
}

func (t tree) writeProcess(p process) error {
	dir := filepath.Join(t.proc, strconv.Itoa(p.Pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	files := map[string][]byte{
		"stat":    procStat(p),
		"status":  procStatus(p),
		"cmdline": procCmdline(p),
		"io":      procIO(p),
	}
	for i, th := range p.threads() {
		rel := filepath.Join("task", strconv.Itoa(th.Pid))
		if err := os.MkdirAll(filepath.Join(dir, rel), 0o755); err != nil {
			return err
		}
		th.Args = []string{fmt.Sprintf("%s-%d", p.comm(), i)}
		files[filepath.Join(rel, "stat")] = procStat(th)
	}
	for name, data := range files {
		if err := writeFile(filepath.Join(dir, name), data); err != nil {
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

// memUsage holds the memory values of a container's cgroup, in bytes.
type memUsage struct {
	Current, Anon, File, ActiveFile, InactiveFile uint64
	Shmem, Kernel, Sock                           uint64
}

// memUsage splits the container's memory. MemNow is the working set, which
// dop computes as memory.current minus inactive_file; 40% of the page cache
// is inactive, 10% is shmem. Current is the sum of Anon, File, Kernel and
// Sock.
func (c *container) memUsage() memUsage {
	m := memUsage{File: uint64(c.MemFile)}
	m.InactiveFile = m.File * 4 / 10
	m.Shmem = m.File / 10
	m.ActiveFile = m.File - m.InactiveFile - m.Shmem
	now := uint64(c.MemNow)
	m.Kernel = now / 25
	m.Sock = now / 500
	m.Current = now + m.InactiveFile
	m.Anon = m.Current - m.File - m.Kernel - m.Sock
	return m
}

// memPeak returns memory.peak: the most the simulation lets memory.current
// reach.
func (c *container) memPeak() uint64 {
	peak := c.Mem + c.MemSwing + c.MemFile*0.4
	if c.MemLimit > 0 {
		peak = min(peak, c.MemLimit)
	}
	return max(uint64(peak), c.memUsage().Current)
}

// swap returns the swap usage and limit, 0 for no limit. Only containers
// near their memory limit swap; the limit is Docker's default, as much as
// the memory limit.
func (c *container) swap() (current uint64, limit float64) {
	if c.MemLimit > 0 && c.Mem > 0.8*c.MemLimit {
		current = 48 * mib
	}
	return current, c.MemLimit
}

// memory returns memory.current and memory.stat.
func memory(c *container) (current, stat []byte) {
	m := c.memUsage()
	current = fmt.Appendf(nil, "%d\n", m.Current)
	stat = fmt.Appendf(nil,
		"anon %d\nfile %d\nkernel %d\nkernel_stack %d\npagetables %d\nsock %d\nshmem %d\n"+
			"inactive_anon %d\nactive_anon %d\ninactive_file %d\nactive_file %d\nslab %d\n",
		m.Anon, m.File, m.Kernel, m.Kernel/8, m.Kernel/4, m.Sock, m.Shmem,
		// Shmem is on the anonymous LRU lists.
		m.Anon-m.Anon/2+m.Shmem, m.Anon/2, m.InactiveFile, m.ActiveFile, m.Kernel/2)
	return current, stat
}

func memEvents(c *container) []byte {
	return fmt.Appendf(nil, "low 0\nhigh 0\nmax %d\noom %d\noom_kill %d\noom_group_kill 0\n",
		c.MemMaxEvents, c.OOMKills, c.OOMKills)
}

// diskIO holds a container's cumulative traffic on one block device.
type diskIO struct {
	Major, Minor               int
	RBytes, WBytes, RIOs, WIOs uint64
}

// disks splits the container's disk traffic: most goes to the main disk, a
// sliver to a second one.
func (c *container) disks() []diskIO {
	k := c.c
	part := func(major int, share float64) diskIO {
		return diskIO{major, 0, uint64(k.RBytes * share), uint64(k.WBytes * share),
			uint64(k.RIOs * share), uint64(k.WIOs * share)}
	}
	disks := []diskIO{part(8, 0.95)}
	if k.RBytes+k.WBytes > 0 {
		disks = append(disks, part(259, 0.05))
	}
	return disks
}

func ioStat(c *container) []byte {
	var b bytes.Buffer
	for _, d := range c.disks() {
		fmt.Fprintf(&b, "%d:%d rbytes=%d wbytes=%d rios=%d wios=%d dbytes=0 dios=0\n",
			d.Major, d.Minor, d.RBytes, d.WBytes, d.RIOs, d.WIOs)
	}
	return b.Bytes()
}

// iface is one line of a net/dev file.
type iface struct {
	Name               string
	Rx, RxPk, Tx, TxPk float64
}

// interfaces returns the interfaces in the container's network namespace.
func (c *container) interfaces() []iface {
	k := c.c
	lo := iface{"lo", k.LoBytes, k.LoPk, k.LoBytes, k.LoPk}
	if len(c.Nets) < 2 {
		return []iface{lo, {"eth0", k.RxBytes, k.RxPk, k.TxBytes, k.TxPk}}
	}
	out := []iface{lo}
	for i := range c.Nets {
		f := c.netShare(i)
		out = append(out, iface{"eth" + strconv.Itoa(i), k.RxBytes * f, k.RxPk * f, k.TxBytes * f, k.TxPk * f})
	}
	return out
}

func netDev(ifaces []iface) []byte {
	var b bytes.Buffer
	b.WriteString("Inter-|   Receive                                                |  Transmit\n")
	b.WriteString(" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n")
	for _, i := range ifaces {
		fmt.Fprintf(&b, "%6s: %8d %7d    0    0    0     0          0         0 %8d %7d    0    0    0     0       0          0\n",
			i.Name, uint64(i.Rx), uint64(i.RxPk), uint64(i.Tx), uint64(i.TxPk))
	}
	return b.Bytes()
}

// writeHostNet writes the host's /proc/net/dev: the interfaces the
// host-network container sees, and the bridges.
func (t tree) writeHostNet(s *sim) error {
	var ifaces []iface
	for _, c := range s.containers {
		if c.NetworkMode == "host" {
			ifaces = c.interfaces()
			break
		}
	}
	for _, n := range s.networks {
		if name := n.bridge(); name != "" {
			ifaces = append(ifaces, iface{name, n.Rx, n.RxPk, n.Tx, n.TxPk})
		}
	}
	dir := filepath.Join(t.proc, "net")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "dev"), netDev(ifaces))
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
