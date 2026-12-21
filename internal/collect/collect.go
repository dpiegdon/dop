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

// Collector produces snapshots from a store and a metrics source.
type Collector struct {
	Store  *docker.Store
	Source Source

	mu       sync.Mutex
	focus    string
	netFocus string
	kick     chan struct{}
}

// New returns a collector.
func New(store *docker.Store, source Source) *Collector {
	return &Collector{Store: store, Source: source, kick: make(chan struct{}, 1)}
}

// SetFocus names the container whose processes snapshots should include,
// or "" for none, and triggers a snapshot.
func (c *Collector) SetFocus(id string) {
	c.mu.Lock()
	c.focus = id
	c.mu.Unlock()
	c.Kick()
}

// SetNetworkFocus names the network whose containers' traffic snapshots should
// include, or "" for none, and triggers a snapshot.
func (c *Collector) SetNetworkFocus(networkID string) {
	c.mu.Lock()
	c.netFocus = networkID
	c.mu.Unlock()
	c.Kick()
}

// Kick asks Run for a snapshot now rather than at the next tick.
func (c *Collector) Kick() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

func target(ct *docker.Container) sample.Target {
	return sample.Target{ID: ct.ID, Pid: ct.Pid, HostNet: ct.NetworkMode == "host", CPULimit: ct.CPULimit}
}

// Snapshot samples all running containers now.
func (c *Collector) Snapshot(now time.Time) table.Snapshot {
	c.mu.Lock()
	focus, netFocus := c.focus, c.netFocus
	c.mu.Unlock()

	containers := c.Store.Containers()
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
	host, metrics := c.Source.Sample(now, targets)
	snap := table.Snapshot{Time: now, Host: host, Err: c.Store.Err(), Entries: make([]table.Entry, len(containers))}
	for i, ct := range containers {
		snap.Entries[i] = table.Entry{C: ct, M: metrics[ct.ID]}
	}
	if focused != nil {
		snap.ProcsFor = focus
		snap.Procs, snap.ProcsOK = c.Source.Processes(now, target(focused))
	}
	c.extend(&snap, now)
	c.endpointRates(&snap, now, netFocus)
	return snap
}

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
		case <-c.Store.Changed:
		case <-c.kick:
		}
	}
}
