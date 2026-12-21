// Package sample reads per-container resource usage from the local cgroup v2
// tree and /proc, and turns counters into rates between successive samples.
package sample

// Config says where the kernel interfaces are mounted. Tests and cmd/dopfake
// point these at fake trees.
type Config struct {
	CgroupRoot string // default /sys/fs/cgroup
	ProcRoot   string // default /proc
}

// Target identifies one running container to sample.
type Target struct {
	ID      string // full container ID
	Pid     int    // init process as seen from the host
	HostNet bool   // container shares the host network namespace
}

// Metrics is one container's usage at a sample. Limits are 0 when unset.
type Metrics struct {
	// OK is false when the container's cgroup could not be found or read;
	// all other fields are then zero.
	OK bool
	// HasRates is false on the first sample of a container, when there is
	// no earlier reading to compute rates from.
	HasRates bool

	CPUPercent float64 // 100 = one full core
	CPULimit   float64 // in cores, from cpu.max
	// Throttled is the number of CFS periods in which the container was
	// throttled since the previous sample.
	Throttled uint64

	MemUsage uint64 // bytes, memory.current minus inactive_file
	MemLimit uint64 // bytes, from memory.max
	OOMKills uint64 // total since the cgroup was created

	Pids      uint64
	PidsLimit uint64

	DiskRead  float64 // bytes per second
	DiskWrite float64

	// NetOK is false when network counters are unavailable or meaningless
	// (host network mode, unreadable /proc/PID/net/dev).
	NetOK bool
	NetRx float64 // bytes per second, all interfaces except lo
	NetTx float64
}

// Host is the machine-wide usage at a sample.
type Host struct {
	CPUs       int
	CPUPercent float64 // 100 = one full core, so up to 100*CPUs
	MemTotal   uint64  // bytes
	MemUsed    uint64  // bytes, MemTotal minus MemAvailable
}
