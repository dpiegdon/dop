package sample

import (
	"bytes"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// EndpointTarget is one container's attachment to a network.
type EndpointTarget struct {
	ID  string // full container ID
	Pid int    // init process as seen from the host
	MAC string // of the container's interface on the network
	// Only is set when the container is on no other network.
	Only bool
}

// endpointState is what the sampler remembers about one endpoint.
type endpointState struct {
	target EndpointTarget
	iface  string // interface with the target's MAC, "" if unknown or Only

	hasBase  bool
	baseTime time.Time
	base     [2]uint64 // rx, tx

	rate IfRate
}

// EndpointRates returns the traffic of each target on its network, by
// container ID. A target has rates once it has been read twice and is absent
// when its interface cannot be determined. State for containers not in
// targets is discarded.
func (s *Sampler) EndpointRates(now time.Time, targets []EndpointTarget) map[string]IfRate {
	states := make(map[string]*endpointState, len(targets))
	rates := make(map[string]IfRate, len(targets))
	for _, t := range targets {
		st := s.endpoints[t.ID]
		if st == nil || st.target != t {
			st = &endpointState{target: t}
		}
		if !st.hasBase || now.Sub(st.baseTime) >= minInterval {
			cur, err := s.readEndpoint(st)
			if err != nil {
				if denied(err) {
					rates[t.ID] = IfRate{Denied: true}
				}
				continue
			}
			st.update(now, cur)
		}
		states[t.ID] = st
		if st.hasBase {
			rates[t.ID] = st.rate
		}
	}
	s.endpoints = states
	return rates
}

// update computes the rate from the baseline to cur and makes cur the new
// baseline.
func (st *endpointState) update(now time.Time, cur [2]uint64) {
	b := st.base
	st.rate = IfRate{NoRates: true, RxBytes: cur[0], TxBytes: cur[1]}
	if st.hasBase && cur[0] >= b[0] && cur[1] >= b[1] {
		secs := now.Sub(st.baseTime).Seconds()
		st.rate.Rx, st.rate.Tx, st.rate.NoRates = float64(cur[0]-b[0])/secs, float64(cur[1]-b[1])/secs, false
	}
	st.hasBase, st.baseTime, st.base = true, now, cur
}

// readEndpoint reads the byte counters of st's target, looking up its
// interface first if that is not known, gone or recreated.
func (s *Sampler) readEndpoint(st *endpointState) (cur [2]uint64, err error) {
	t := st.target
	if t.Only {
		cur[0], cur[1], err = s.readNetDev(t.Pid)
		return cur, err
	}
	if t.Pid <= 0 || t.MAC == "" {
		return cur, fs.ErrNotExist
	}
	dir := filepath.Join(s.cfg.ProcRoot, strconv.Itoa(t.Pid))
	data, err := s.r.read(filepath.Join(dir, "net", "dev"))
	if err != nil {
		return cur, err
	}
	ifaces := make(map[string][2]uint64)
	parseNetDev(data, func(name []byte, rx, tx uint64) {
		if string(name) != "lo" {
			ifaces[string(name)] = [2]uint64{rx, tx}
		}
	})
	if cur, ok := ifaces[st.iface]; ok && cur[0] >= st.base[0] && cur[1] >= st.base[1] {
		return cur, nil
	}
	// Through the container's root, since its sysfs mount shows its own
	// network namespace.
	sys := filepath.Join(dir, "root", "sys", "class", "net")
	err = fs.ErrNotExist
	for name, c := range ifaces {
		addr, rerr := s.r.read(filepath.Join(sys, name, "address"))
		if denied(rerr) {
			err = rerr
		}
		if rerr == nil && strings.EqualFold(string(bytes.TrimSpace(addr)), t.MAC) {
			if name != st.iface {
				// Another interface's counters are no baseline.
				st.iface, st.hasBase = name, false
			}
			return c, nil
		}
	}
	return cur, err
}
