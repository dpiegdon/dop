// Package sample reads per-container resource usage from the local cgroup v2
// tree and /proc, and turns counters into rates between successive samples.
package sample

import (
	"math"
	"time"
)

// Config says where the kernel interfaces are mounted.
type Config struct {
	CgroupRoot string // default /sys/fs/cgroup
	ProcRoot   string // default /proc
}

// Target identifies one running container to sample.
type Target struct {
	ID      string // full container ID
	Pid     int    // init process as seen from the host
	HostNet bool   // container shares the host network namespace
	// CPULimit is the configured CPU limit in cores, 0 for none. It is for
	// sources that cannot read cpu.max.
	CPULimit float64
	// Threads asks Processes for the threads of each process.
	Threads bool
}

// Metrics is one container's usage at a sample. Limits are 0 when unset.
type Metrics struct {
	// OK is false when the container's cgroup could not be found or read;
	// all other fields are then zero.
	OK bool
	// HasRates is false until there is an earlier reading to compute rates
	// from.
	HasRates bool

	CPUPercent float64 // 100 = one full core
	CPULimit   float64 // in cores
	// Throttled is the number of CFS periods in which the container was
	// throttled in the interval the rates cover.
	Throttled uint64

	MemUsage uint64 // bytes, without inactive page cache
	MemLimit uint64 // bytes
	OOMKills uint64 // total since the cgroup was created

	Pids      uint64
	PidsLimit uint64

	DiskRead  float64 // bytes per second
	DiskWrite float64

	// NetOK is false in host network mode and when the network counters
	// cannot be read.
	NetOK bool
	// NetDenied is set when the network counters cannot be read for lack
	// of permission.
	NetDenied bool
	NetRx     float64 // bytes per second, all interfaces except lo
	NetTx     float64

	// Totals since the container started, from the first sample on. The
	// network totals are valid with NetOK.
	CPUTime                       time.Duration
	DiskReadBytes, DiskWriteBytes uint64
	NetRxBytes, NetTxBytes        uint64

	Memory Memory
	PSI    PSI
}

// Value is a number that is unknown unless OK is set.
type Value struct {
	N  uint64
	OK bool
}

// NoLimit is the value of a limit that is known to be unset.
const NoLimit = math.MaxUint64

// Memory is a container's memory by kind, in bytes, and its memory events.
type Memory struct {
	Current Value // all memory charged, with inactive page cache
	Peak    Value // highest Current

	Anon                     Value
	File                     Value // page cache, with Shmem
	ActiveFile, InactiveFile Value
	Shmem                    Value
	Kernel                   Value
	Sock                     Value

	Swap      Value
	SwapLimit Value // NoLimit when unset

	Events MemoryEvents
}

// MemoryEvents counts the entries of memory.events since the cgroup was
// created.
type MemoryEvents struct {
	Low, High, Max, OOM, OOMKill Value
}

// PSI is a container's pressure stall information.
type PSI struct {
	CPU, Memory, IO Pressure
}

// Pressure says how long tasks waited for one resource: at least one task
// (Some), or all of them at once (Full).
type Pressure struct {
	Some, Full Stall
}

// Stall is one line of a pressure file, unknown unless OK is set.
type Stall struct {
	OK bool
	// Avg10, Avg60 and Avg300 are the percentage of time stalled over the
	// last 10, 60 and 300 seconds.
	Avg10, Avg60, Avg300 float64
	TotalUsec            uint64
}

// Known reports whether any of the three resources has a Some line.
func (p *PSI) Known() bool {
	return p.CPU.Some.OK || p.Memory.Some.OK || p.IO.Some.OK
}

// Highest returns the largest Some.Avg10 of the three resources, 0 if none
// is known.
func (p *PSI) Highest() float64 {
	return max(p.CPU.Some.Avg10, p.Memory.Some.Avg10, p.IO.Some.Avg10)
}

// Host is the machine-wide usage at a sample.
type Host struct {
	CPUs       int
	CPUPercent float64 // 100 = one full core, so up to 100*CPUs
	MemTotal   uint64  // bytes
	MemUsed    uint64  // bytes, MemTotal minus MemAvailable
}

// Process is one process of a container.
type Process struct {
	Pid   int // as seen from the host
	NSPid int // as seen inside the container, 0 if unknown
	PPid  int // parent, as seen from the host
	UID   int // effective user ID, -1 if unknown
	// User is UID's name in the container's /etc/passwd, "" if unknown.
	User  string
	State byte // R, S, D, Z, T, ... from /proc/PID/stat
	// StartTime tells a recycled PID from the original process; 0 if
	// unknown.
	StartTime uint64
	// Comm is the kernel's short command name; Cmdline the full command
	// line with arguments joined by spaces, empty for kernel threads and
	// zombies.
	Comm    string
	Cmdline string
	Threads int
	RSS     uint64 // resident memory in bytes
	// Tasks are the threads of a process that has more than one, when
	// asked for: Thread is set, Pid is the thread ID, PPid the process,
	// Comm the thread's name; they have a state and CPU usage only.
	Tasks  []Process
	Thread bool

	// HasRates is false the first time a process is seen.
	HasRates   bool
	CPUPercent float64 // 100 = one full core

	// IOOK is false when /proc/PID/io is not readable, as is usual without
	// root.
	IOOK bool
	// IODenied and UserDenied are set when /proc/PID/io, or the
	// container's passwd file, cannot be read for lack of permission.
	IODenied, UserDenied bool
	ReadRate             float64 // bytes per second actually read from storage
	WriteRate            float64

	// Totals since the process started, from the first sight on.
	// CPUTimeOK says whether CPUTime is known; the byte totals are valid
	// with IOOK.
	CPUTimeOK             bool
	CPUTime               time.Duration
	ReadBytes, WriteBytes uint64
}
