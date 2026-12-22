// Package sample reads per-container resource usage from the local cgroup v2
// tree and /proc, and turns counters into rates between successive samples.
package sample

import "time"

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
