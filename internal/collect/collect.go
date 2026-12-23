// Package collect joins the container model with fresh metrics into the
// snapshots the front ends display.
package collect

import (
	"context"
	"sync"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/table"
)

// Source provides metrics. It is only ever called from one goroutine.
type Source interface {
	Sample(now time.Time, targets []sample.Target) (sample.Host, map[string]sample.Metrics)
	Processes(now time.Time, t sample.Target) ([]sample.Process, bool)
}

// interfaceSource is a Source that also knows host interface traffic.
type interfaceSource interface {
	Interfaces(now time.Time) map[string]sample.IfRate
}

// endpointSource is a Source that also knows container traffic per network.
type endpointSource interface {
	EndpointRates(now time.Time, targets []sample.EndpointTarget) map[string]sample.IfRate
}

// fallenSource is a Source that can report having switched to a fallback.
type fallenSource interface {
	Fallen() bool
}

// Collector produces snapshots from a store and a metrics source.
type Collector struct {
	store  *docker.Store
	source Source
	kick   chan struct{} // asks Run for a snapshot

	mu       sync.Mutex // guards the fields below
	focus    string     // container ID
	netFocus string     // network ID
	threads  bool       // list threads with the processes
}

// New returns a Collector for the containers in store and the metrics of source.
func New(store *docker.Store, source Source) *Collector {
	return &Collector{store: store, source: source, kick: make(chan struct{}, 1)}
}

// SetFocus names the container whose processes snapshots should include,
// or "" for none, and triggers a snapshot.
func (c *Collector) SetFocus(id string) {
	c.mu.Lock()
	c.focus = id
	c.mu.Unlock()
	c.requestSnapshot()
}

// SetThreads says whether process lists include threads, and triggers a
// snapshot.
func (c *Collector) SetThreads(on bool) {
	c.mu.Lock()
	c.threads = on
	c.mu.Unlock()
	c.requestSnapshot()
}

// SetNetworkFocus names the network whose containers' traffic snapshots should
// include, or "" for none, and triggers a snapshot.
func (c *Collector) SetNetworkFocus(networkID string) {
	c.mu.Lock()
	c.netFocus = networkID
	c.mu.Unlock()
	c.requestSnapshot()
}

// requestSnapshot asks Run for a snapshot now rather than at the next tick.
func (c *Collector) requestSnapshot() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// target returns what a Source needs to know about ct.
func target(ct *docker.Container) sample.Target {
	return sample.Target{ID: ct.ID, Pid: ct.Pid, HostNet: ct.NetworkMode == "host", CPULimit: ct.CPULimit}
}

// Snapshot samples all running containers now.
func (c *Collector) Snapshot(now time.Time) table.Snapshot {
	c.mu.Lock()
	focus, netFocus, threads := c.focus, c.netFocus, c.threads
	c.mu.Unlock()

	containers := c.store.Containers()
	targets := make([]sample.Target, 0, len(containers))
	var focused *docker.Container
	for _, ct := range containers {
		if ct.Running() {
			targets = append(targets, target(ct))
			if ct.ID == focus {
				focused = ct
			}
		}
	}
	host, metrics := c.source.Sample(now, targets)
	snap := table.Snapshot{Time: now, Host: host, Err: c.store.Err(), Entries: make([]table.Entry, len(containers))}
	for i, ct := range containers {
		snap.Entries[i] = table.Entry{C: ct, M: metrics[ct.ID]}
	}
	if focused != nil {
		snap.ProcsFor = focus
		t := target(focused)
		t.Threads = threads
		snap.Procs, snap.ProcsOK = c.source.Processes(now, t)
	}
	c.extend(&snap, now)
	c.endpointRates(&snap, now, netFocus)
	return snap
}

// changeGap is the pause before the snapshot that follows a change.
const changeGap = 100 * time.Millisecond

// Run calls emit with a snapshot every interval, and also right after the
// container set changes or a snapshot is asked for, until ctx ends.
func (c *Collector) Run(ctx context.Context, interval time.Duration, emit func(table.Snapshot)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		emit(c.Snapshot(time.Now()))
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-c.kick:
		case <-c.store.Changed:
			// A stream of events must not turn into a stream of snapshots.
			select {
			case <-ctx.Done():
				return
			case <-time.After(changeGap):
			}
		}
	}
}
