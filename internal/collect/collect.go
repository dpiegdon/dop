// Package collect joins the container model with fresh metrics into the
// snapshots the front ends display.
package collect

import (
	"context"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/table"
)

// Collector produces snapshots from a store and a sampler.
type Collector struct {
	Store   *docker.Store
	Sampler *sample.Sampler
}

// Snapshot samples all running containers now.
func (c *Collector) Snapshot(now time.Time) table.Snapshot {
	containers := c.Store.Containers()
	targets := make([]sample.Target, 0, len(containers))
	for _, ct := range containers {
		if ct.Running() {
			targets = append(targets, sample.Target{ID: ct.ID, Pid: ct.Pid, HostNet: ct.NetworkMode == "host"})
		}
	}
	host, metrics := c.Sampler.Sample(now, targets)
	snap := table.Snapshot{Time: now, Host: host, Err: c.Store.Err(), Entries: make([]table.Entry, len(containers))}
	for i, ct := range containers {
		snap.Entries[i] = table.Entry{C: ct, M: metrics[ct.ID]}
	}
	return snap
}

// Run calls emit with a snapshot every interval, and also right after the
// container set changes, until ctx ends.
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
		}
	}
}
