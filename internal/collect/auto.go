package collect

import (
	"time"

	"github.com/dpiegdon/dop/internal/sample"
)

// autoMisses is how many samples must come back empty before the
// fallback takes over. A container that has just started may have no cgroup
// yet.
const autoMisses = 2

// Auto reads from Primary and switches to Fallback for good when Primary has
// never seen a container although some are running, as when the daemon's
// cgroup tree is not on this machine.
type Auto struct {
	Primary, Fallback Source

	fallen bool
	proven bool // the primary has delivered data at least once
	misses int  // empty samples so far
}

// Fallen reports whether the fallback is in use.
func (a *Auto) Fallen() bool { return a.fallen }

// Sample implements Source.
func (a *Auto) Sample(now time.Time, targets []sample.Target) (sample.Host, map[string]sample.Metrics) {
	if a.fallen {
		return a.Fallback.Sample(now, targets)
	}
	host, metrics := a.Primary.Sample(now, targets)
	if a.proven || len(targets) == 0 {
		return host, metrics
	}
	for _, m := range metrics {
		if m.OK {
			a.proven = true
			return host, metrics
		}
	}
	if a.misses++; a.misses < autoMisses {
		return host, metrics
	}
	a.fallen = true
	return a.Fallback.Sample(now, targets)
}

// Processes implements Source.
func (a *Auto) Processes(now time.Time, t sample.Target) ([]sample.Process, bool) {
	if a.fallen {
		return a.Fallback.Processes(now, t)
	}
	return a.Primary.Processes(now, t)
}

// Interfaces returns host interface traffic, nil if the active source lacks it.
func (a *Auto) Interfaces(now time.Time) map[string]sample.IfRate {
	if a.fallen {
		return nil
	}
	if s, ok := a.Primary.(interfaceSource); ok {
		return s.Interfaces(now)
	}
	return nil
}

// EndpointRates returns container traffic per network, nil if the active
// source lacks it.
func (a *Auto) EndpointRates(now time.Time, targets []sample.EndpointTarget) map[string]sample.IfRate {
	if a.fallen {
		return nil
	}
	if s, ok := a.Primary.(endpointSource); ok {
		return s.EndpointRates(now, targets)
	}
	return nil
}
