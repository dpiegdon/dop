package sample

import (
	"maps"
	"time"
)

// minInterval is the shortest gap between readings that moves a rate
// baseline. A quicker re-sample returns the previous rates.
const minInterval = 100 * time.Millisecond

// Sampler reads container and host metrics and keeps the previous counters
// needed to compute rates. It is not safe for concurrent use.
type Sampler struct {
	cfg        Config
	r          reader
	host       hostState
	containers map[string]*containerState // by container ID
	procs      processState
	ifaces     ifaceState
	endpoints  map[string]*endpointState // by container ID
}

// containerState is what the sampler remembers about one container.
type containerState struct {
	pid int
	dir string // resolved cgroup directory, "" if unknown

	hasBase  bool
	baseTime time.Time
	base     counters

	last         rates
	lastHasRates bool
}

// rates are the values derived from counter deltas.
type rates struct {
	cpu       float64
	throttled uint64
	diskRead  float64
	diskWrite float64
	netRx     float64
	netTx     float64
}

// New returns a Sampler. Empty roots in cfg default to /sys/fs/cgroup and
// /proc.
func New(cfg Config) *Sampler {
	if cfg.CgroupRoot == "" {
		cfg.CgroupRoot = "/sys/fs/cgroup"
	}
	if cfg.ProcRoot == "" {
		cfg.ProcRoot = "/proc"
	}
	return &Sampler{cfg: cfg, containers: make(map[string]*containerState)}
}

// Sample reads the host and every target at time now. The result map is
// keyed by Target.ID. State for containers not in targets is discarded.
func (s *Sampler) Sample(now time.Time, targets []Target) (Host, map[string]Metrics) {
	host := s.sampleHost(now)
	out := make(map[string]Metrics, len(targets))
	for _, t := range targets {
		out[t.ID] = s.sampleContainer(now, t)
	}
	maps.DeleteFunc(s.containers, func(id string, _ *containerState) bool {
		_, ok := out[id]
		return !ok
	})
	return host, out
}

func (s *Sampler) sampleContainer(now time.Time, t Target) Metrics {
	st := s.containers[t.ID]
	if st == nil || st.pid != t.Pid {
		st = &containerState{pid: t.Pid}
		s.containers[t.ID] = st
	}
	if st.dir == "" {
		st.dir = s.resolveCgroup(t)
	}
	if st.dir == "" {
		return Metrics{}
	}

	var m Metrics
	var cur counters
	if !s.readCgroup(st.dir, &m, &cur) {
		// The cgroup may have been recreated elsewhere.
		gone := st.dir
		*st = containerState{pid: t.Pid}
		dir := s.resolveCgroup(t)
		if dir == "" || dir == gone || !s.readCgroup(dir, &m, &cur) {
			return Metrics{}
		}
		st.dir = dir
	}

	if !t.HostNet {
		cur.rx, cur.tx, cur.netOK = s.readNetDev(t.Pid)
	}
	m.NetOK = cur.netOK

	st.update(now, cur)
	m.HasRates = st.lastHasRates
	m.CPUPercent = st.last.cpu
	m.Throttled = st.last.throttled
	m.DiskRead = st.last.diskRead
	m.DiskWrite = st.last.diskWrite
	if m.NetOK {
		m.NetRx = st.last.netRx
		m.NetTx = st.last.netTx
	}
	return m
}

// update computes rates from the baseline to cur and makes cur the new
// baseline, unless now is too close to the baseline.
func (st *containerState) update(now time.Time, cur counters) {
	elapsed := now.Sub(st.baseTime)
	if st.hasBase && elapsed < minInterval {
		return
	}
	var r rates
	if st.hasBase {
		b := st.base
		secs := elapsed.Seconds()
		if b.cpuOK && cur.cpuOK {
			r.cpu = counterRate(b.cpuUsec, cur.cpuUsec, secs) / 1e6 * 100
			if cur.throttled >= b.throttled {
				r.throttled = cur.throttled - b.throttled
			}
		}
		if b.ioOK && cur.ioOK && cur.rbytes >= b.rbytes && cur.wbytes >= b.wbytes {
			r.diskRead = float64(cur.rbytes-b.rbytes) / secs
			r.diskWrite = float64(cur.wbytes-b.wbytes) / secs
		}
		if b.netOK && cur.netOK && cur.rx >= b.rx && cur.tx >= b.tx {
			r.netRx = float64(cur.rx-b.rx) / secs
			r.netTx = float64(cur.tx-b.tx) / secs
		}
	}
	st.last = r
	st.lastHasRates = st.hasBase
	st.hasBase = true
	st.baseTime = now
	st.base = cur
}

// counterRate is the increase per second, or 0 for a counter that went
// backwards.
func counterRate(prev, cur uint64, secs float64) float64 {
	if cur < prev {
		return 0
	}
	return float64(cur-prev) / secs
}
