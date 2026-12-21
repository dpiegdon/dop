package sample

import (
	"bytes"
	"path/filepath"
	"time"
)

// hostState is the previous /proc/stat reading.
type hostState struct {
	hasBase  bool
	baseTime time.Time
	total    uint64
	idle     uint64
	percent  float64
}

// sampleHost reads machine-wide CPU and memory usage.
func (s *Sampler) sampleHost(now time.Time) Host {
	data, _ := s.r.read(filepath.Join(s.cfg.ProcRoot, "stat")) // nil on error
	total, idle, cpus, ok := parseProcStat(data)
	h := Host{CPUs: cpus}
	if ok {
		h.CPUPercent = s.hostCPU(now, total, idle, cpus)
	} else {
		s.host = hostState{}
	}
	if data, err := s.r.read(filepath.Join(s.cfg.ProcRoot, "meminfo")); err == nil {
		total, _ := keyedValue(data, "MemTotal:")
		avail, _ := keyedValue(data, "MemAvailable:")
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
	if prev.hasBase && now.Sub(prev.baseTime) < minInterval {
		return prev.percent
	}
	var pct float64
	if prev.hasBase && total > prev.total && idle >= prev.idle && total-prev.total >= idle-prev.idle {
		dTotal := total - prev.total
		busy := dTotal - (idle - prev.idle)
		pct = float64(busy) / float64(dTotal) * 100 * float64(cpus)
	}
	s.host = hostState{hasBase: true, baseTime: now, total: total, idle: idle, percent: pct}
	return pct
}

// parseProcStat returns total and idle (idle+iowait) ticks from the
// aggregate "cpu" line and the number of "cpuN" lines.
func parseProcStat(data []byte) (total, idle uint64, cpus int, ok bool) {
	for line := range bytes.SplitSeq(data, []byte("\n")) {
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
		// user nice system idle iowait irq softirq steal; the guest times
		// after these are already included in user and nice.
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
