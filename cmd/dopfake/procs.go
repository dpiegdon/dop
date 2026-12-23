package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	pageSize = 4096
	// tickUsec is the length of a USER_HZ=100 tick in microseconds.
	tickUsec = 10000
	// hostUptime is the host's uptime at program start. It must exceed every
	// container's uptime.
	hostUptime = 13 * day
	// shimOffset is how far the fake containerd-shim pid, the parent of a
	// container's init process, is below the init pid. It has no proc entry.
	shimOffset = 9
	// busyCPU is the usage in cores from which a process shows as running.
	busyCPU = 0.2
)

// procSpec describes one process of a container. The first process of a
// container is its init and the parent of all others.
type procSpec struct {
	// NSpid is the pid inside the container: 1 for init. It must stay below
	// 90, see hostPid.
	NSpid int
	UID   int // also used as GID
	Args  []string
	Comm  string // "" = derived from Args[0]

	// Weights that split the container's CPU time, memory and disk traffic
	// between its processes. They need not sum to 1.
	CPU, Mem, IO float64
	// Threads is the thread count; processes with 0 evenly share what is
	// left of the container's pids.current.
	Threads int
}

// passwd is the /etc/passwd of every container.
const passwd = `root:x:0:0:root:/root:/bin/sh
nginx:x:101:101:nginx:/nonexistent:/bin/false
postgres:x:999:999::/var/lib/postgresql:/bin/sh
app:x:1000:1000::/app:/bin/sh
nobody:x:65534:65534:nobody:/nonexistent:/bin/false
`

// comm returns the kernel's short name for the process.
func (p procSpec) comm() string {
	name := p.Comm
	if name == "" {
		// Process titles look like "nginx: worker process".
		name, _, _ = strings.Cut(p.Args[0], " ")
		name = filepath.Base(strings.TrimSuffix(name, ":"))
	}
	return name[:min(len(name), 15)]
}

// process is the current state of one process of a running container.
type process struct {
	procSpec
	Pid, PPid    int // as seen from the host
	State        string
	Utime, Stime uint64 // USER_HZ ticks
	Start        uint64 // USER_HZ ticks since boot
	NumThreads   int
	RSS          uint64 // pages
	RBytes       uint64
	WBytes       uint64
}

// hostPid is the host pid of a process. Init pids are at least 100 apart, see
// allocPid, so neither children nor shims collide with other containers.
func (c *container) hostPid(p procSpec) int {
	return c.Pid + p.NSpid - 1
}

// pids returns the host pids of the container's processes, init first.
func (c *container) pids() []int {
	pids := make([]int, len(c.Procs))
	for i, p := range c.Procs {
		pids[i] = c.hostPid(p)
	}
	return pids
}

// processes derives the state of the container's processes from that of the
// container. As the weights are constant, the processes' counters are as
// monotonic as the container's and always sum to them, up to rounding down.
func (c *container) processes(boot time.Time) []process {
	var cpu, mem, io float64
	spare, sharing := int(c.PidsNow), 0
	for _, p := range c.Procs {
		cpu += p.CPU
		mem += p.Mem
		io += p.IO
		spare -= p.Threads
		if p.Threads == 0 {
			sharing++
		}
	}
	share := func(weight, sum float64) float64 {
		if sum == 0 {
			return 0
		}
		return weight / sum
	}

	started := uint64(c.Started.Sub(boot).Microseconds() / tickUsec)
	procs := make([]process, len(c.Procs))
	for i, sp := range c.Procs {
		cpuShare, ioShare := share(sp.CPU, cpu), share(sp.IO, io)
		p := process{
			procSpec:   sp,
			Pid:        c.hostPid(sp),
			PPid:       c.Pid,
			State:      "S (sleeping)",
			Utime:      uint64(c.c.UserUsec * cpuShare / tickUsec),
			Stime:      uint64(c.c.SystemUsec * cpuShare / tickUsec),
			Start:      started + uint64(c.startOffset+i),
			NumThreads: sp.Threads,
			RSS:        uint64(c.MemNow * share(sp.Mem, mem) / pageSize),
			RBytes:     uint64(c.c.RBytes * ioShare),
			WBytes:     uint64(c.c.WBytes * ioShare),
		}
		if i == 0 {
			p.PPid = c.Pid - shimOffset
		}
		if c.CPUNow*cpuShare >= busyCPU {
			p.State = "R (running)"
		}
		if sp.Threads == 0 {
			p.NumThreads = max(spare/sharing, 1)
			spare -= p.NumThreads
			sharing--
		}
		procs[i] = p
	}
	return procs
}

// procStat formats /proc/PID/stat, 52 fields as in proc_pid_stat(5).
// maxFakeThreads caps the threads written per process.
const maxFakeThreads = 16

// threads returns the threads of a process with more than one: the first
// has the process's ID and half of its CPU time, the others share the rest.
func (p process) threads() []process {
	n := min(p.NumThreads, maxFakeThreads)
	if n < 2 {
		return nil
	}
	out := make([]process, n)
	for i := range out {
		t := p
		t.PPid = p.Pid
		if i == 0 {
			t.Utime, t.Stime = p.Utime/2, p.Stime/2
		} else {
			t.Pid = 200000 + p.Pid*maxFakeThreads + i
			t.Utime, t.Stime = p.Utime/2/uint64(n-1), p.Stime/2/uint64(n-1)
			t.State = "S"
		}
		out[i] = t
	}
	return out
}

func procStat(p process) []byte {
	return fmt.Appendf(nil,
		"%d (%s) %c %d %d %d 0 -1 4194560 1200 0 3 0 %d %d 0 0 20 0 %d 0 %d %d %d "+
			"18446744073709551615 1 1 0 0 0 0 0 0 0 0 0 0 17 %d 0 0 0 0 0 0 0 0 0 0 0 0 0\n",
		p.Pid, p.comm(), p.State[0], p.PPid, p.Pid, p.Pid, p.Utime, p.Stime,
		p.NumThreads, p.Start, p.vsize(), p.RSS, p.Pid%hostCPUs)
}

// vsize is a plausible virtual size in bytes: more than the resident memory,
// plus a stack mapping per thread.
func (p process) vsize() uint64 {
	return 2*p.RSS*pageSize + uint64(p.NumThreads)*8*mib
}

func procStatus(p process) []byte {
	return fmt.Appendf(nil,
		"Name:\t%s\nState:\t%s\nTgid:\t%d\nPid:\t%d\nPPid:\t%d\n"+
			"Uid:\t%[6]d\t%[6]d\t%[6]d\t%[6]d\nGid:\t%[6]d\t%[6]d\t%[6]d\t%[6]d\n"+
			"NSpid:\t%[4]d\t%[7]d\nVmSize:\t%8[8]d kB\nVmRSS:\t%8[9]d kB\nThreads:\t%[10]d\n",
		p.comm(), p.State, p.Pid, p.Pid, p.PPid, p.UID, p.NSpid,
		p.vsize()/kib, p.RSS*pageSize/kib, p.NumThreads)
}

func procCmdline(p process) []byte {
	return []byte(strings.Join(p.Args, "\x00") + "\x00")
}

// procIO formats /proc/PID/io. rchar and wchar also count cached and network
// I/O, so they exceed the storage traffic.
func procIO(p process) []byte {
	rchar, wchar := p.RBytes*3+20*kib, p.WBytes*2+4*kib
	return fmt.Appendf(nil,
		"rchar: %d\nwchar: %d\nsyscr: %d\nsyscw: %d\nread_bytes: %d\nwrite_bytes: %d\ncancelled_write_bytes: 0\n",
		rchar, wchar, rchar/pageSize, wchar/pageSize, p.RBytes, p.WBytes)
}

// cgroupProcs formats a cgroup.procs file.
func cgroupProcs(pids []int) []byte {
	var b []byte
	for _, pid := range pids {
		b = strconv.AppendInt(b, int64(pid), 10)
		b = append(b, '\n')
	}
	return b
}
