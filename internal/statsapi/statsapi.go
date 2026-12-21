// Package statsapi gets container metrics from the Docker Engine API. It
// stands in for package sample's cgroup sampler where the containers' cgroup
// tree is not on this machine: remote daemons, rootless Docker and Docker
// Desktop.
package statsapi

import (
	"context"
	"sync"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
)

const (
	// minInterval is the shortest gap between readings of one container
	// that moves its rate baseline, as in package sample.
	minInterval = 100 * time.Millisecond

	// maxFetches bounds the concurrent stats requests.
	maxFetches = 16

	// defaultTimeout bounds all requests of one Sample or Processes call.
	defaultTimeout = 3 * time.Second

	// infoInterval is how long the daemon's machine size is cached.
	infoInterval = time.Minute
)

// Source reads metrics through a Docker client and keeps the previous
// counters needed to compute rates. It is not safe for concurrent use.
type Source struct {
	client     *docker.Client
	timeout    time.Duration
	containers map[string]*containerState

	info       docker.Info // zero until the first success
	infoOK     bool
	infoTried  time.Time
	onlineCPUs int // from the latest reading that had it
}

// containerState is what the source remembers about one container.
type containerState struct {
	pid int

	hasBase bool
	baseAt  time.Time // the now of the Sample call that took base
	base    docker.Stats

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

// New returns a Source that asks the daemon behind client.
func New(client *docker.Client) *Source {
	return &Source{
		client:     client,
		timeout:    defaultTimeout,
		containers: make(map[string]*containerState),
	}
}

// Sample reads every target at time now. The result map is keyed by
// Target.ID; containers that could not be read in time have OK false. State
// for containers not in targets is discarded. The host's CPU and memory usage
// are not available from the daemon and stay 0.
func (s *Source) Sample(now time.Time, targets []sample.Target) (sample.Host, map[string]sample.Metrics) {
	readings := s.fetch(now, targets)

	for _, r := range readings {
		if r != nil && r.OnlineCPUs > 0 {
			s.onlineCPUs = r.OnlineCPUs
		}
	}
	host := sample.Host{CPUs: s.info.NCPU, MemTotal: s.info.MemTotal}
	if host.CPUs <= 0 {
		host.CPUs = s.onlineCPUs
	}

	out := make(map[string]sample.Metrics, len(targets))
	for i, t := range targets {
		out[t.ID] = s.metrics(now, t, readings[i])
	}
	for id := range s.containers {
		if _, ok := out[id]; !ok {
			delete(s.containers, id)
		}
	}
	return host, out
}

// fetch gets a reading for each target, nil where that failed, and refreshes
// the machine info if it is due.
func (s *Source) fetch(now time.Time, targets []sample.Target) []*docker.Stats {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()

	var wg sync.WaitGroup
	defer wg.Wait()

	if !s.infoOK || now.Sub(s.infoTried) >= infoInterval {
		s.infoTried = now
		wg.Go(func() {
			if info, err := s.client.Info(ctx); err == nil {
				s.info, s.infoOK = *info, true
			}
		})
	}

	readings := make([]*docker.Stats, len(targets))
	slots := make(chan struct{}, maxFetches)
	for i, t := range targets {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if r, err := s.client.Stats(ctx, t.ID); err == nil && !empty(r) {
				readings[i] = r
			}
		})
	}
	return readings
}

// empty reports whether r is the blank document the daemon returns, without
// an error, for a container that is not running.
func empty(r *docker.Stats) bool {
	return r.Read.IsZero() && r.CPUUsage == 0 && r.MemUsage == 0 && r.Pids == 0
}

// metrics turns a reading, nil if there is none, into t's metrics.
func (s *Source) metrics(now time.Time, t sample.Target, r *docker.Stats) sample.Metrics {
	st := s.containers[t.ID]
	if st == nil {
		st = &containerState{}
		s.containers[t.ID] = st
	}
	if st.pid != t.Pid {
		// The container was restarted, so its counters started over.
		*st = containerState{pid: t.Pid}
	}
	if r == nil {
		return sample.Metrics{}
	}
	if t.HostNet {
		r.NetOK = false
	}

	m := sample.Metrics{
		OK:        true,
		CPULimit:  t.CPULimit,
		MemUsage:  r.MemUsage,
		Pids:      r.Pids,
		PidsLimit: r.PidsLimit,
		NetOK:     r.NetOK,
	}
	// Without a limit Docker reports the host's memory. If the latter is
	// unknown the two cannot be told apart, and no limit is shown.
	if r.MemLimit < s.info.MemTotal {
		m.MemLimit = r.MemLimit
	}

	rt, hasRates := st.update(now, r)
	m.HasRates = hasRates
	m.CPUPercent = rt.cpu
	m.Throttled = rt.throttled
	m.DiskRead = rt.diskRead
	m.DiskWrite = rt.diskWrite
	if m.NetOK {
		m.NetRx = rt.netRx
		m.NetTx = rt.netTx
	}
	return m
}

// update computes rates from the baseline to cur and makes cur the new
// baseline, unless cur is too close to the baseline.
func (st *containerState) update(now time.Time, cur *docker.Stats) (rates, bool) {
	var r rates
	hasRates := st.hasBase
	if hasRates {
		b := &st.base
		elapsed := now.Sub(st.baseAt)
		if !b.Read.IsZero() && !cur.Read.IsZero() {
			elapsed = cur.Read.Sub(b.Read)
		}
		if elapsed < minInterval {
			return st.last, st.lastHasRates
		}
		secs := elapsed.Seconds()
		r.cpu = float64(delta(b.CPUUsage, cur.CPUUsage)) / (secs * 1e9) * 100
		r.throttled = delta(b.Throttled, cur.Throttled)
		r.diskRead = float64(delta(b.DiskRead, cur.DiskRead)) / secs
		r.diskWrite = float64(delta(b.DiskWrite, cur.DiskWrite)) / secs
		if b.NetOK && cur.NetOK {
			r.netRx = float64(delta(b.NetRx, cur.NetRx)) / secs
			r.netTx = float64(delta(b.NetTx, cur.NetTx)) / secs
		}
	}
	st.hasBase = true
	st.baseAt = now
	st.base = *cur
	st.last = r
	st.lastHasRates = hasRates
	return r, hasRates
}

// delta returns the increase of a counter, 0 if it went backwards.
func delta(from, to uint64) uint64 {
	if to < from {
		return 0
	}
	return to - from
}
