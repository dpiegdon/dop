package collect

import (
	"time"

	"github.com/dpiegdon/dop/internal/sample"
)

// Auto reads from a primary source and switches to a fallback for good when
// the primary cannot see any container: the sign that the daemon's cgroup
// tree is not on this machine (remote daemon, rootless Docker, Docker
// Desktop).
type Auto struct {
	Primary, Fallback Source

	fallen bool
	proven bool // the primary has delivered data at least once
	misses int
}

// autoMisses is how many samples in a row must come back empty before the
// fallback takes over. One empty sample can be a container that has just
// started and has no cgroup yet.
const autoMisses = 2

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

// Interfaces returns host interface traffic when the active source has it.
func (a *Auto) Interfaces(now time.Time) map[string]sample.IfRate {
	if a.fallen {
		return nil
	}
	if s, ok := a.Primary.(interfaceSource); ok {
		return s.Interfaces(now)
	}
	return nil
}

// EndpointRates returns container traffic on a network when the active source
// has it.
func (a *Auto) EndpointRates(now time.Time, targets []sample.EndpointTarget) map[string]sample.IfRate {
	if a.fallen {
		return nil
	}
	if s, ok := a.Primary.(endpointSource); ok {
		return s.EndpointRates(now, targets)
	}
	return nil
}

// interfaceSource is a Source that also knows host interface traffic.
type interfaceSource interface {
	Interfaces(now time.Time) map[string]sample.IfRate
}

// endpointSource is a Source that also knows container traffic per network.
type endpointSource interface {
	EndpointRates(now time.Time, targets []sample.EndpointTarget) map[string]sample.IfRate
}
