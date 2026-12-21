package collect

import (
	"time"

	"github.com/dpiegdon/dop/internal/table"
)

// fallenSource is a Source that can report having switched to a fallback.
type fallenSource interface {
	Fallen() bool
}

// extend adds the non-container parts of the model to snap.
func (c *Collector) extend(snap *table.Snapshot, now time.Time) {
	snap.Networks = c.Store.Networks()
	snap.Volumes = c.Store.Volumes()
	snap.Images = c.Store.Images()
	snap.Log = c.Store.Log()
	if s, ok := c.Source.(interfaceSource); ok {
		snap.IfRates = s.Interfaces(now)
	}
	if s, ok := c.Source.(fallenSource); ok {
		snap.Fallback = s.Fallen()
	}
}
