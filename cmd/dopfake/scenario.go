package main

import (
	"time"

	"github.com/dpiegdon/dop/internal/docker"
)

const (
	kib = 1 << 10
	mib = 1 << 20
	gib = 1 << 30
)

// Host shape.
const (
	hostCPUs     = 8
	hostMemTotal = 16 * gib
	// hostBaseCPU is the load outside any container, in cores.
	hostBaseCPU = 0.35
	// hostBaseMem is memory used outside containers (kernel, system daemons).
	hostBaseMem = 1800 * mib
	// hostPageCache is reclaimable page cache counted in MemAvailable but
	// not in MemFree.
	hostPageCache = 3 * gib
)

// Worker lifecycle timing.
const (
	workerRunFor  = 20 * time.Second
	workerDownFor = 5 * time.Second
)

// spec describes one container of the scenario and how it behaves.
type spec struct {
	Name, Image             string
	Project, Service, Index string // compose labels; Project "" = standalone
	State                   string
	Health                  string
	ExitCode                int
	Up                      time.Duration // uptime at program start
	RestartCount            int
	NetworkMode             string
	// Cgroupfs selects the /docker/<id> cgroup layout instead of the
	// systemd /system.slice/docker-<id>.scope one.
	Cgroupfs bool
	// Lifecycle makes the container die and restart periodically.
	Lifecycle bool

	CPU      float64 // mean usage in cores
	CPUSwing float64 // amplitude of the slow sine wave, in cores
	CPULimit float64 // cores; 0 = no limit
	// SysShare is the fraction of CPU time spent in the kernel.
	SysShare float64

	Mem      float64 // mean working set in bytes (current minus inactive_file)
	MemSwing float64
	MemFile  float64 // page cache charged to the cgroup
	MemLimit float64 // bytes; 0 = no limit
	// MemMaxEvents and OOMKills seed memory.events.
	MemMaxEvents, OOMKills uint64

	Pids      uint64
	PidsLimit uint64 // 0 = no limit

	ReadBps, WriteBps float64 // disk throughput
	RxBps, TxBps      float64 // network throughput
}

func compose(project, service, index string) map[string]string {
	return map[string]string{
		docker.LabelProject: project,
		docker.LabelService: service,
		docker.LabelNumber:  index,
	}
}

// scenario is the simulated host's container set.
var scenario = []spec{
	{
		Name: "shop-web-1", Image: "shop/web:2.4.1", Project: "shop", Service: "web", Index: "1",
		State: "running", Health: "healthy", Up: 3*time.Hour + 12*time.Minute,
		CPU: 0.55, CPUSwing: 0.15, CPULimit: 2, SysShare: 0.15,
		Mem: 380 * mib, MemSwing: 40 * mib, MemFile: 60 * mib, MemLimit: 1 * gib,
		Pids: 23, ReadBps: 2 * kib, WriteBps: 15 * kib, RxBps: 450 * kib, TxBps: 1.8 * mib,
	},
	{
		Name: "shop-web-2", Image: "shop/web:2.4.1", Project: "shop", Service: "web", Index: "2",
		State: "running", Health: "healthy", Up: 3*time.Hour + 11*time.Minute,
		CPU: 0.50, CPUSwing: 0.18, CPULimit: 2, SysShare: 0.15,
		Mem: 410 * mib, MemSwing: 35 * mib, MemFile: 55 * mib, MemLimit: 1 * gib,
		Pids: 21, ReadBps: 1 * kib, WriteBps: 12 * kib, RxBps: 420 * kib, TxBps: 1.6 * mib,
	},
	{
		Name: "shop-db-1", Image: "postgres:16.4", Project: "shop", Service: "db", Index: "1",
		State: "running", Health: "healthy", Up: 2*24*time.Hour + 5*time.Hour,
		CPU: 0.85, CPUSwing: 0.25, SysShare: 0.3,
		Mem: 0.9 * 1.5 * gib, MemSwing: 15 * mib, MemFile: 90 * mib, MemLimit: 1.5 * gib,
		MemMaxEvents: 41, OOMKills: 2,
		Pids: 34, ReadBps: 1.2 * mib, WriteBps: 14 * mib, RxBps: 900 * kib, TxBps: 650 * kib,
	},
	{
		Name: "shop-worker-1", Image: "shop/worker:2.4.1", Project: "shop", Service: "worker", Index: "1",
		State: "running", Up: 4 * time.Minute, RestartCount: 7, Lifecycle: true,
		// Demand exceeds the quota, so usage stays pinned at it.
		CPU: 0.65, CPULimit: 0.5, SysShare: 0.05,
		Mem: 150 * mib, MemSwing: 20 * mib, MemFile: 10 * mib,
		Pids: 61, PidsLimit: 100, WriteBps: 40 * kib, RxBps: 30 * kib, TxBps: 25 * kib,
	},
	{
		Name: "shop-cache-1", Image: "redis:7.4", Project: "shop", Service: "cache", Index: "1",
		State: "running", Up: 2*24*time.Hour + 5*time.Hour,
		CPU: 0.03, CPUSwing: 0.01, SysShare: 0.4,
		Mem: 48 * mib, MemSwing: 2 * mib, MemFile: 4 * mib,
		Pids: 6, WriteBps: 3 * kib, RxBps: 120 * kib, TxBps: 380 * kib,
	},
	{
		Name: "monitoring-prometheus-1", Image: "prom/prometheus:v2.54.1",
		Project: "monitoring", Service: "prometheus", Index: "1",
		State: "running", Up: 9*24*time.Hour + 2*time.Hour,
		CPU: 0.12, CPUSwing: 0.05, SysShare: 0.1,
		Mem: 620 * mib, MemSwing: 30 * mib, MemFile: 300 * mib,
		Pids: 14, ReadBps: 50 * kib, WriteBps: 600 * kib, RxBps: 200 * kib, TxBps: 40 * kib,
	},
	{
		Name: "monitoring-grafana-1", Image: "grafana/grafana:11.2.0",
		Project: "monitoring", Service: "grafana", Index: "1",
		State: "running", Up: 9*24*time.Hour + 2*time.Hour,
		CPU: 0.02, CPUSwing: 0.01, SysShare: 0.2,
		Mem: 140 * mib, MemSwing: 10 * mib, MemFile: 30 * mib, MemLimit: 512 * mib,
		Pids: 19, ReadBps: 1 * kib, WriteBps: 4 * kib, RxBps: 15 * kib, TxBps: 60 * kib,
	},
	{
		Name: "monitoring-node-exporter-1", Image: "prom/node-exporter:v1.8.2",
		Project: "monitoring", Service: "node-exporter", Index: "1",
		State: "running", Up: 9*24*time.Hour + 2*time.Hour, NetworkMode: "host",
		CPU: 0.01, CPUSwing: 0.005, SysShare: 0.5,
		Mem: 18 * mib, MemSwing: 1 * mib, MemFile: 2 * mib,
		Pids: 7, RxBps: 1.5 * mib, TxBps: 2.5 * mib,
	},
	{
		Name: "batch-job-1", Image: "shop/batch:2.4.1", Project: "batch", Service: "job", Index: "1",
		State: "exited", ExitCode: 1, Up: 6 * time.Hour,
	},
	{
		Name: "registry", Image: "registry:2.8",
		State: "running", Up: 12*24*time.Hour + 3*time.Hour, Cgroupfs: true,
		CPU: 0.001, SysShare: 0.3,
		Mem: 12 * mib, MemFile: 1 * mib,
		Pids: 8, RxBps: 100, TxBps: 100,
	},
	{
		Name: "scratchpad", Image: "ubuntu:24.04",
		State: "running", Health: "unhealthy", Up: 37 * time.Minute, RestartCount: 4, Cgroupfs: true,
		CPU: 0.08, CPUSwing: 0.06, SysShare: 0.2,
		Mem: 64 * mib, MemSwing: 8 * mib, MemFile: 20 * mib,
		Pids: 3, ReadBps: 10 * kib, WriteBps: 5 * kib, RxBps: 2 * kib, TxBps: 1 * kib,
	},
}
