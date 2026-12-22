package sample

import (
	"path/filepath"
	"time"
)

// IfRate is the traffic of a network interface or of a container on a network.
type IfRate struct {
	Rx, Tx float64 // bytes per second
	// Denied is set, with no rates, when the counters cannot be read for
	// lack of permission.
	Denied bool
}

// ifaceState holds the previous counters of the host's interfaces.
type ifaceState struct {
	baseTime time.Time
	base     map[string][2]uint64 // rx, tx; nil if there is no reading
	rates    map[string]IfRate
}

// Interfaces returns the traffic rates of the host's network interfaces by
// name, from /proc/net/dev. An interface appears once it has been seen in
// two readings; the result is nil when the file cannot be read.
func (s *Sampler) Interfaces(now time.Time) map[string]IfRate {
	st := &s.ifaces
	if st.base != nil && now.Sub(st.baseTime) < minInterval {
		return st.rates
	}
	data, err := s.r.read(filepath.Join(s.cfg.ProcRoot, "net", "dev"))
	if err != nil {
		*st = ifaceState{}
		return nil
	}
	secs := now.Sub(st.baseTime).Seconds()
	cur := make(map[string][2]uint64, len(st.base))
	rates := make(map[string]IfRate, len(st.base))
	parseNetDev(data, func(name []byte, rx, tx uint64) {
		cur[string(name)] = [2]uint64{rx, tx}
		// A counter going backwards means the interface was recreated.
		if b, ok := st.base[string(name)]; ok && rx >= b[0] && tx >= b[1] {
			rates[string(name)] = IfRate{Rx: float64(rx-b[0]) / secs, Tx: float64(tx-b[1]) / secs}
		}
	})
	st.baseTime, st.base, st.rates = now, cur, rates
	return rates
}
