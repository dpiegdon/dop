package main

import (
	"fmt"
	"math"
)

// pressureFiles are the PSI files of a cgroup.
var pressureFiles = [3]string{"cpu.pressure", "memory.pressure", "io.pressure"}

// stall is one line of a pressure file: percentages averaged over 10, 60 and
// 300 seconds, and the total stall time.
type stall struct {
	Avg       [3]float64
	TotalUsec float64
}

// advance adds dt seconds during which tasks were stalled for percent of the
// time.
func (s *stall) advance(dt, percent float64) {
	for i, window := range [3]float64{10, 60, 300} {
		s.Avg[i] += (percent - s.Avg[i]) * (1 - math.Exp(-dt/window))
	}
	s.TotalUsec += percent / 100 * dt * 1e6
}

// pressure is the content of one pressure file.
type pressure struct {
	Some, Full stall
}

func (p *pressure) advance(dt, some, full float64) {
	p.Some.advance(dt, some)
	p.Full.advance(dt, full)
}

func (p *pressure) file() []byte {
	var b []byte
	for _, l := range []struct {
		name string
		s    *stall
	}{{"some", &p.Some}, {"full", &p.Full}} {
		b = fmt.Appendf(b, "%s avg10=%.2f avg60=%.2f avg300=%.2f total=%d\n",
			l.name, l.s.Avg[0], l.s.Avg[1], l.s.Avg[2], uint64(l.s.TotalUsec))
	}
	return b
}

// stepPressure advances the pressure by dt seconds: on the CPU from usage
// and throttling, on memory from usage above 80% of the limit, on I/O from
// the disk throughput.
func (c *container) stepPressure(dt float64) {
	some, full := 4*c.CPUNow, 0.0
	if c.CPULimit > 0 && c.CPUNow >= 0.98*c.CPULimit {
		some, full = 62, 48
	}
	c.psi[0].advance(dt, some, full)

	some = 0
	if c.MemLimit > 0 {
		some = max(c.MemNow/c.MemLimit-0.8, 0) * 130
	}
	c.psi[1].advance(dt, some, some*0.6)

	some = min((c.ReadBps+c.WriteBps)/(2*mib), 60)
	c.psi[2].advance(dt, some, some*0.7)
}
