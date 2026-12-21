package sample

import (
	"bytes"
	"path/filepath"
	"time"
)

// hostState is the previous /proc/stat reading.
type hostState struct {
	has     bool
	time    time.Time
	total   uint64
	idle    uint64
	percent float64
}

// sampleHost reads machine-wide CPU and memory usage.
func (s *Sampler) sampleHost(now time.Time) Host {
	var h Host
	if data, err := s.r.read(filepath.Join(s.cfg.ProcRoot, "stat")); err == nil {
		total, idle, cpus, ok := parseProcStat(data)
		h.CPUs = cpus
		if ok {
			h.CPUPercent = s.hostCPU(now, total, idle, cpus)
		} else {
			s.host = hostState{}
		}
	} else {
		s.host = hostState{}
	}
	if data, err := s.r.read(filepath.Join(s.cfg.ProcRoot, "meminfo")); err == nil {
		total, _ := meminfoValue(data, "MemTotal:")
		avail, _ := meminfoValue(data, "MemAvailable:")
		h.MemTotal = total * 1024
		if avail <= total {
			h.MemUsed = (total - avail) * 1024
		}
	}
	return h
}

// hostCPU turns cumulative tick counts into a percentage, following the
// same baseline rules as the container rates.
func (s *Sampler) hostCPU(now time.Time, total, idle uint64, cpus int) float64 {
	prev := s.host
	if prev.has && now.Sub(prev.time) < minInterval {
		return prev.percent
	}
	var pct float64
	if prev.has && total > prev.total && idle >= prev.idle && total-prev.total >= idle-prev.idle {
		dTotal := total - prev.total
		busy := dTotal - (idle - prev.idle)
		pct = float64(busy) / float64(dTotal) * 100 * float64(cpus)
	}
	s.host = hostState{has: true, time: now, total: total, idle: idle, percent: pct}
	return pct
}

// parseProcStat returns total and idle (idle+iowait) ticks from the
// aggregate "cpu" line and the number of "cpuN" lines.
func parseProcStat(data []byte) (total, idle uint64, cpus int, ok bool) {
	for len(data) > 0 {
		var line []byte
		line, data = nextLine(data)
		name, rest := nextField(line)
		if !bytes.HasPrefix(name, []byte("cpu")) {
			continue
		}
		if len(name) > 3 {
			if _, isNum := parseUint(name[3:]); isNum {
				cpus++
			}
			continue
		}
		// user nice system idle iowait irq softirq steal; guest time is
		// already included in user and nice, so later fields are ignored.
		n := 0
		for ; n < 8; n++ {
			var f []byte
			f, rest = nextField(rest)
			v, good := parseUint(f)
			if !good {
				break
			}
			total += v
			if n == 3 || n == 4 {
				idle += v
			}
		}
		ok = n >= 4
	}
	return total, idle, cpus, ok
}

// meminfoValue returns the number on the line starting with key.
func meminfoValue(data []byte, key string) (uint64, bool) {
	for len(data) > 0 {
		var line []byte
		line, data = nextLine(data)
		k, rest := nextField(line)
		if string(k) == key {
			v, _ := nextField(rest)
			return parseUint(v)
		}
	}
	return 0, false
}
