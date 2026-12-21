package sample

import "time"

// minInterval is the shortest gap between samples of one container that
// moves its rate baseline. Rates over shorter gaps are mostly noise, so a
// quick re-sample reuses the previous rates.
const minInterval = 100 * time.Millisecond

// Sampler reads container and host metrics and keeps the previous counters
// needed to compute rates. It is not safe for concurrent use.
type Sampler struct {
	cfg        Config
	r          reader
	host       hostState
	containers map[string]*containerState
	gen        uint64
	procs      processState
	ifaces     ifaceState
	endpoints  map[string]*endpointState // by container ID
}

// containerState is what the sampler remembers about one container.
type containerState struct {
	gen uint64 // last Sample call that saw this container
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
	s.gen++
	host := s.sampleHost(now)
	out := make(map[string]Metrics, len(targets))
	for _, t := range targets {
		out[t.ID] = s.sampleContainer(now, t)
	}
	for id, st := range s.containers {
		if st.gen != s.gen {
			delete(s.containers, id)
		}
	}
	return host, out
}

func (s *Sampler) sampleContainer(now time.Time, t Target) Metrics {
	st := s.containers[t.ID]
	if st == nil {
		st = &containerState{pid: t.Pid}
		s.containers[t.ID] = st
	}
	st.gen = s.gen
	if st.pid != t.Pid {
		st.pid = t.Pid
		st.dir = ""
		st.resetBase()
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
		// The cached directory went away; the cgroup may have been
		// recreated elsewhere.
		dir := s.resolveCgroup(t)
		if dir == "" || dir == st.dir || !s.readCgroup(dir, &m, &cur) {
			st.dir = ""
			st.resetBase()
			return Metrics{}
		}
		st.dir = dir
		st.resetBase()
	}

	if !t.HostNet {
		cur.rx, cur.tx, cur.netOK = s.readNetDev(t.Pid)
	}
	m.NetOK = cur.netOK

	r, hasRates := st.update(now, cur)
	m.HasRates = hasRates
	m.CPUPercent = r.cpu
	m.Throttled = r.throttled
	m.DiskRead = r.diskRead
	m.DiskWrite = r.diskWrite
	if m.NetOK {
		m.NetRx = r.netRx
		m.NetTx = r.netTx
	}
	return m
}

func (st *containerState) resetBase() {
	st.hasBase = false
	st.base = counters{}
	st.last = rates{}
	st.lastHasRates = false
}

// update computes rates from the baseline to cur and makes cur the new
// baseline, unless now is too close to the baseline.
func (st *containerState) update(now time.Time, cur counters) (rates, bool) {
	if st.hasBase && now.Sub(st.baseTime) < minInterval {
		return st.last, st.lastHasRates
	}
	var r rates
	hasRates := st.hasBase
	if hasRates {
		b := st.base
		secs := now.Sub(st.baseTime).Seconds()
		if b.cpuOK && cur.cpuOK {
			if cur.cpuUsec >= b.cpuUsec {
				r.cpu = float64(cur.cpuUsec-b.cpuUsec) / (secs * 1e6) * 100
			}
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
	st.hasBase = true
	st.baseTime = now
	st.base = cur
	st.last = r
	st.lastHasRates = hasRates
	return r, hasRates
}
