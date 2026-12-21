package collect

import (
	"time"

	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/table"
)

// extend adds the non-container parts of the model to snap.
func (c *Collector) extend(snap *table.Snapshot, now time.Time) {
	snap.Networks = c.store.Networks()
	snap.Volumes = c.store.Volumes()
	snap.Images = c.store.Images()
	snap.Log = c.store.Log()
	if s, ok := c.source.(interfaceSource); ok {
		snap.IfRates = s.Interfaces(now)
	}
	if s, ok := c.source.(fallenSource); ok {
		snap.Fallback = s.Fallen()
	}
}

// endpointRates adds the traffic of the running containers on the given
// network to snap. Without a network it lets the source discard its state.
func (c *Collector) endpointRates(snap *table.Snapshot, now time.Time, networkID string) {
	s, ok := c.source.(endpointSource)
	if !ok {
		return
	}
	if networkID == "" {
		s.EndpointRates(now, nil)
		return
	}
	var targets []sample.EndpointTarget
	for _, e := range snap.Entries {
		if !e.C.Running() || target(e.C).HostNet {
			continue
		}
		for _, ep := range e.C.Networks {
			if ep.NetworkID == networkID {
				targets = append(targets, sample.EndpointTarget{
					ID: e.C.ID, Pid: e.C.Pid, MAC: ep.MAC, Only: len(e.C.Networks) == 1,
				})
				break
			}
		}
	}
	snap.EndpointRatesFor = networkID
	snap.EndpointRates = s.EndpointRates(now, targets)
}
