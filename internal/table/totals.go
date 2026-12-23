package table

import (
	"fmt"
	"time"

	"github.com/dpiegdon/dop/internal/sample"
)

// Mode selects what the usage columns show.
type Mode int

// Modes, in the order the UI cycles through them.
const (
	Rates       Mode = iota
	SinceSwitch      // amounts since Baseline.At
	SinceStart       // counters since the container, process or interface started
	numModes
)

// Next returns the mode after m, wrapping around.
func (m Mode) Next() Mode { return (m + 1) % numModes }

// PerSecond is the unit suffix of rates: "/s" in Rates, "" otherwise.
func (m Mode) PerSecond() string {
	if m == Rates {
		return "/s"
	}
	return ""
}

// Totals says how cumulative counters are shown.
type Totals struct {
	Mode Mode
	// Base is the baseline of SinceSwitch; nil counts from zero.
	Base *Baseline
}

// Note describes a totals mode for titles, "" for Rates.
func (t Totals) Note() string {
	switch {
	case t.Mode == SinceStart:
		return "totals since start"
	case t.Mode == SinceSwitch && t.Base != nil && !t.Base.At.IsZero():
		return "totals since " + t.Base.At.Local().Format("15:04:05")
	case t.Mode == SinceSwitch:
		return "totals since now"
	}
	return ""
}

// Amounts are cumulative counters as shown in a totals mode.
type Amounts struct {
	CPU                 time.Duration
	NetRx, NetTx        uint64
	DiskRead, DiskWrite uint64
	// CPUOK and IOOK say, for processes, whether CPU and the disk values
	// are known.
	CPUOK, IOOK bool
}

// Baseline holds the counters at the switch to SinceSwitch. Counters of
// containers and interfaces are taken from the first snapshot observed;
// those of a container's processes, and of the containers on a network,
// from the first snapshot that carries them. Counters seen later, or lower
// than their baseline (a restart), count from zero.
type Baseline struct {
	At     time.Time // time of the snapshot the container counters are from
	values map[string]uint64
	scopes map[string]bool // parts of a snapshot already captured
}

// NewBaseline returns an empty baseline; Observe fills it.
func NewBaseline() *Baseline {
	return &Baseline{values: map[string]uint64{}, scopes: map[string]bool{}}
}

// Observe captures the parts of snap not captured before and resets the
// baselines of counters that went below them.
func (b *Baseline) Observe(snap *Snapshot) {
	if snap.Time.IsZero() {
		return
	}
	forEachCounter(snap, func(scope, key string, cur uint64) {
		if !b.scopes[scope] {
			b.values[key] = cur
			return
		}
		if cur < b.values[key] {
			delete(b.values, key)
		}
	})
	if !b.scopes[scopeContainers] {
		b.At = snap.Time
	}
	for _, scope := range snapshotScopes(snap) {
		b.scopes[scope] = true
	}
}

const (
	scopeContainers = "containers"
	scopeIfaces     = "interfaces"
)

// snapshotScopes lists the parts of snap whose counters forEachCounter
// visits.
func snapshotScopes(snap *Snapshot) []string {
	scopes := []string{scopeContainers}
	if snap.IfRates != nil {
		scopes = append(scopes, scopeIfaces)
	}
	if snap.ProcsFor != "" && snap.ProcsOK {
		scopes = append(scopes, "procs:"+snap.ProcsFor)
	}
	if snap.EndpointRatesFor != "" {
		scopes = append(scopes, "endpoints:"+snap.EndpointRatesFor)
	}
	return scopes
}

// forEachCounter calls fn with every known counter of snap, its scope and
// its baseline key.
func forEachCounter(snap *Snapshot, fn func(scope, key string, cur uint64)) {
	for _, e := range snap.Entries {
		if !e.M.OK {
			continue
		}
		k := containerKey(e.C.ID)
		m := &e.M
		fn(scopeContainers, k+"cpu", uint64(m.CPUTime))
		fn(scopeContainers, k+"read", m.DiskReadBytes)
		fn(scopeContainers, k+"write", m.DiskWriteBytes)
		if m.NetOK {
			fn(scopeContainers, k+"rx", m.NetRxBytes)
			fn(scopeContainers, k+"tx", m.NetTxBytes)
		}
	}
	for name, r := range snap.IfRates {
		if !r.Denied {
			k := IfaceKey(name)
			fn(scopeIfaces, k+"rx", r.RxBytes)
			fn(scopeIfaces, k+"tx", r.TxBytes)
		}
	}
	if snap.ProcsFor != "" && snap.ProcsOK {
		scope := "procs:" + snap.ProcsFor
		each := func(p *sample.Process) {
			k := procKey(p)
			if p.CPUTimeOK {
				fn(scope, k+"cpu", uint64(p.CPUTime))
			}
			if p.IOOK {
				fn(scope, k+"read", p.ReadBytes)
				fn(scope, k+"write", p.WriteBytes)
			}
		}
		for i := range snap.Procs {
			p := &snap.Procs[i]
			each(p)
			for j := range p.Tasks {
				each(&p.Tasks[j])
			}
		}
	}
	if snap.EndpointRatesFor != "" {
		scope := "endpoints:" + snap.EndpointRatesFor
		for id, r := range snap.EndpointRates {
			if !r.Denied {
				k := EndpointKey(snap.EndpointRatesFor, id)
				fn(scope, k+"rx", r.RxBytes)
				fn(scope, k+"tx", r.TxBytes)
			}
		}
	}
}

func containerKey(id string) string { return "c:" + id + ":" }

func procKey(p *sample.Process) string {
	if p.Thread {
		return fmt.Sprintf("t:%d:%d:", p.Pid, p.StartTime)
	}
	return fmt.Sprintf("p:%d:%d:", p.Pid, p.StartTime)
}

// IfaceKey identifies the counters of a host interface for Totals.Traffic.
func IfaceKey(name string) string { return "i:" + name + ":" }

// EndpointKey identifies the counters of a container on a network for
// Totals.Traffic.
func EndpointKey(networkID, containerID string) string {
	return "e:" + networkID + ":" + containerID + ":"
}

// amount is what the counter key shows at value cur: cur, or in SinceSwitch
// its increase over the baseline.
func (t Totals) amount(key string, cur uint64) uint64 {
	if t.Mode != SinceSwitch || t.Base == nil {
		return cur
	}
	b := t.Base.values[key]
	if cur < b {
		return cur
	}
	return cur - b
}

// Container returns the amounts of a container's metrics.
func (t Totals) Container(id string, m *sample.Metrics) Amounts {
	var a Amounts
	if !m.OK {
		return a
	}
	k := containerKey(id)
	a.CPU = time.Duration(t.amount(k+"cpu", uint64(m.CPUTime)))
	a.DiskRead = t.amount(k+"read", m.DiskReadBytes)
	a.DiskWrite = t.amount(k+"write", m.DiskWriteBytes)
	if m.NetOK {
		a.NetRx = t.amount(k+"rx", m.NetRxBytes)
		a.NetTx = t.amount(k+"tx", m.NetTxBytes)
	}
	return a
}

// Process returns the amounts of a process.
func (t Totals) Process(p *sample.Process) Amounts {
	a := Amounts{CPUOK: p.CPUTimeOK, IOOK: p.IOOK}
	k := procKey(p)
	if p.CPUTimeOK {
		a.CPU = time.Duration(t.amount(k+"cpu", uint64(p.CPUTime)))
	}
	if p.IOOK {
		a.DiskRead = t.amount(k+"read", p.ReadBytes)
		a.DiskWrite = t.amount(k+"write", p.WriteBytes)
	}
	return a
}

// add accumulates b into a.
func (a *Amounts) add(b Amounts) {
	a.CPU += b.CPU
	a.NetRx += b.NetRx
	a.NetTx += b.NetTx
	a.DiskRead += b.DiskRead
	a.DiskWrite += b.DiskWrite
}

// Traffic formats the received and sent bytes of r: rates in Rates, amounts
// otherwise. key is from IfaceKey or EndpointKey. ok is false when there is
// nothing to show. Denied values are the caller's to mark.
func (t Totals) Traffic(key string, r sample.IfRate) (rx, tx string, ok bool) {
	in, out, ok := t.traffic(key, r)
	if !ok {
		return "", "", false
	}
	return Bytes(in), Bytes(out), true
}

// traffic returns the values Traffic formats.
func (t Totals) traffic(key string, r sample.IfRate) (rx, tx float64, ok bool) {
	switch {
	case r.Denied || t.Mode == Rates && r.NoRates:
		return 0, 0, false
	case t.Mode == Rates:
		return r.Rx, r.Tx, true
	}
	return float64(t.amount(key+"rx", r.RxBytes)), float64(t.amount(key+"tx", r.TxBytes)), true
}

// CPUTime formats a CPU time like "12.3s", "4m05s", "1h23m", "2d03h", from
// 100 days on "123d"; in at most six characters below 100000 days.
func CPUTime(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d.%ds", d/time.Second, d%time.Second/(100*time.Millisecond))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", d/time.Minute, d%time.Minute/time.Second)
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", d/time.Hour, d%time.Hour/time.Minute)
	case d < 100*24*time.Hour:
		return fmt.Sprintf("%dd%02dh", d/(24*time.Hour), d%(24*time.Hour)/time.Hour)
	}
	return fmt.Sprintf("%dd", d/(24*time.Hour))
}
