package main

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"math/rand/v2"
	"time"

	"github.com/dpiegdon/dop/internal/fakedocker"
)

// cfsPeriod is the CFS bandwidth period in microseconds, as in cpu.max.
const cfsPeriod = 100000

// counters are a cgroup's and network namespace's cumulative values. They
// are floats so fractional increments per step are not lost; writers round
// down.
type counters struct {
	UserUsec, SystemUsec         float64
	NrPeriods, NrThrottled       float64
	ThrottledUsec                float64
	RBytes, WBytes, RIOs, WIOs   float64
	RxBytes, TxBytes, RxPk, TxPk float64
	LoBytes, LoPk                float64
}

// container is a spec plus its simulated state.
type container struct {
	spec
	ID       string
	Pid      int
	Started  time.Time
	Restarts int
	State    string
	Health   string
	ExitCode int
	// DownSince is when a Lifecycle container last died.
	DownSince time.Time

	c counters
	// Instantaneous values from the last step.
	CPUNow, MemNow float64
	PidsNow        uint64
	startOffset    int     // ticks from Started to init's start time
	phase          float64 // offsets the sine waves so containers differ
	noise          float64 // smoothed noise, in cores
	nextLog        time.Time
}

// host holds machine-wide cumulative CPU time per CPU, in USER_HZ ticks.
type host struct {
	// cpu[i] holds user, nice, system, idle, iowait, irq, softirq, steal.
	cpu [hostCPUs][8]float64
	// MemUsed is the last step's memory used by containers and the system,
	// excluding page cache.
	MemUsed float64
}

// sim is the whole simulated machine.
type sim struct {
	d          *fakedocker.Daemon
	containers []*container
	host       host
	networks   []*network
	volumes    []*vol
	pulled     bool      // pulledImage has arrived
	flipped    time.Time // when HealthFlips containers last changed
	start      time.Time
	boot       time.Time
	last       time.Time
	nextPid    int
	rng        *rand.Rand
}

func newSim(d *fakedocker.Daemon, now time.Time) *sim {
	s := &sim{d: d, start: now, boot: now.Add(-hostUptime), last: now, flipped: now, nextPid: 2817, rng: rand.New(rand.NewPCG(1, 2))}
	s.addResources(now)
	for i, sp := range scenario {
		sum := sha256.Sum256([]byte("dopfake/" + sp.Name))
		c := &container{
			spec:        sp,
			ID:          hex.EncodeToString(sum[:]),
			Started:     now.Add(-sp.Up),
			Restarts:    sp.RestartCount,
			State:       sp.State,
			Health:      sp.Health,
			ExitCode:    sp.ExitCode,
			phase:       float64(i) * 1.7,
			startOffset: i * 8, // at most 8 processes each
		}
		if c.State == "running" {
			c.Pid = s.allocPid()
			c.seed(now)
			s.addTraffic(c, c.c.RxBytes, c.c.TxBytes, c.c.RxPk, c.c.TxPk)
		}
		s.containers = append(s.containers, c)
		d.Set(c.docker(), "")
		s.seedLogs(c, now)
	}
	// Give the host CPU counters a plausible history (a few days of uptime).
	for i := range s.host.cpu {
		up := 3.2 * 24 * 3600 * 100.0
		s.host.cpu[i] = [8]float64{up * 0.08, up * 0.001, up * 0.03, up * 0.88, up * 0.005, 0, up * 0.002, 0}
	}
	return s
}

func (s *sim) allocPid() int {
	s.nextPid += 100 + s.rng.IntN(900)
	return s.nextPid
}

// seed gives a running container counters consistent with its uptime, so
// totals look lived-in. A freshly started container starts from zero.
func (c *container) seed(now time.Time) {
	c.c = counters{}
	up := now.Sub(c.Started).Seconds()
	c.advance(up, c.clampCPU(c.CPU))
}

// clampCPU caps a CPU demand in cores at the container's quota.
func (c *container) clampCPU(cpu float64) float64 {
	if c.CPULimit > 0 {
		cpu = min(cpu, c.CPULimit)
	}
	return max(cpu, 0)
}

// advance adds dt seconds of activity at cpu cores.
func (c *container) advance(dt, cpu float64) {
	usec := cpu * dt * 1e6
	c.c.UserUsec += usec * (1 - c.SysShare)
	c.c.SystemUsec += usec * c.SysShare
	if c.CPULimit > 0 {
		periods := dt * 1e6 / cfsPeriod
		c.c.NrPeriods += periods
		// Throttling only happens when demand reaches the quota.
		if cpu >= 0.98*c.CPULimit {
			c.c.NrThrottled += periods * 0.85
			c.c.ThrottledUsec += periods * 0.85 * 40000
		}
	}
	c.c.RBytes += c.ReadBps * dt
	c.c.WBytes += c.WriteBps * dt
	c.c.RIOs += c.ReadBps / 16384 * dt
	c.c.WIOs += c.WriteBps / 32768 * dt
	c.c.RxBytes += c.RxBps * dt
	c.c.TxBytes += c.TxBps * dt
	c.c.RxPk += c.RxBps / 900 * dt
	c.c.TxPk += c.TxBps / 1100 * dt
	c.c.LoBytes += 300 * dt
	c.c.LoPk += 3 * dt
}

// docker returns the container's fake daemon view.
func (c *container) docker() fakedocker.Container {
	var labels map[string]string
	if c.Project != "" {
		labels = compose(c.Project, c.Service, c.Index)
	}
	cmd := c.command()
	return fakedocker.Container{
		ID:            c.ID,
		Name:          c.Name,
		Image:         c.Image,
		ImageID:       c.imageID(),
		Labels:        labels,
		State:         c.State,
		Health:        c.Health,
		Pid:           c.Pid,
		ExitCode:      c.ExitCode,
		StartedAt:     c.Started,
		RestartCount:  c.Restarts,
		RestartPolicy: c.RestartPolicy,
		Path:          cmd[0],
		Args:          cmd[1:],
		Env:           c.Env,
		Ports:         c.Ports,
		Mounts:        c.Mounts,
		Networks:      c.endpoints(),
		NetworkMode:   c.NetworkMode,
		CPULimit:      c.CPULimit,
		MemLimit:      int64(c.MemLimit),
		PidsLimit:     int64(c.PidsLimit),
		TTY:           c.TTY,
	}
}

// command returns the container's configured command line.
func (c *container) command() []string {
	if c.Cmd != nil {
		return c.Cmd
	}
	return c.Procs[0].Args
}

// stopped identifies a container that died, for removing its files.
type stopped struct {
	c    *container
	pids []int // host pids it had
}

// step advances the simulation to now. It returns the containers that
// stopped during this step, whose files must be removed.
func (s *sim) step(now time.Time) (gone []stopped) {
	dt := now.Sub(s.last).Seconds()
	s.last = now
	t := now.Sub(s.start).Seconds()

	total := hostBaseCPU + 0.05*math.Sin(t/23)
	mem := float64(hostBaseMem)
	for _, c := range s.containers {
		if c.Lifecycle {
			if pids := s.lifecycle(c, now); pids != nil {
				gone = append(gone, stopped{c, pids})
			}
		}
		if c.State != "running" {
			continue
		}
		// Smoothed noise: an exponential moving average of white noise.
		c.noise = 0.9*c.noise + 0.1*(s.rng.Float64()*2-1)*0.1*(c.CPU+0.01)
		cpu := c.CPU + c.CPUSwing*math.Sin(2*math.Pi*t/40+c.phase) + c.noise
		c.CPUNow = c.clampCPU(cpu)
		c.MemNow = c.Mem + c.MemSwing*math.Sin(2*math.Pi*t/60+c.phase)
		if c.MemLimit > 0 {
			c.MemNow = min(c.MemNow, c.MemLimit-c.MemFile*0.4)
		}
		c.PidsNow = c.Pids
		if c.Pids > 10 {
			c.PidsNow += uint64(2 * (1 + math.Sin(t/7+c.phase)))
		}
		before := c.c
		c.advance(dt, c.CPUNow)
		s.addTraffic(c, c.c.RxBytes-before.RxBytes, c.c.TxBytes-before.TxBytes,
			c.c.RxPk-before.RxPk, c.c.TxPk-before.TxPk)
		s.publishStats(c, now)
		s.stepLogs(c, now)
		total += c.CPUNow
		mem += c.MemNow
	}
	s.host.MemUsed = mem
	s.stepResources(now, dt)
	if now.Sub(s.flipped) >= healthFlipEvery {
		s.flipped = now
		s.flipHealth()
	}

	// Spread the CPU time over the CPUs with a slight, slowly drifting
	// imbalance, normalized so the sum stays equal to total.
	var w [hostCPUs]float64
	var wsum float64
	for i := range w {
		w[i] = 1 + 0.15*math.Sin(float64(i)*1.3+t/30)
		wsum += w[i]
	}
	for i := range s.host.cpu {
		busy := min(total*w[i]/wsum, 1) * dt * 100
		p := &s.host.cpu[i]
		p[0] += busy * 0.75 // user
		p[2] += busy * 0.20 // system
		p[4] += busy * 0.02 // iowait
		p[6] += busy * 0.03 // softirq
		p[3] += dt*100 - busy
	}
	return gone
}

// lifecycle drives a container through periodic die/restart cycles. When
// the container dies it returns the host pids it had, otherwise nil.
func (s *sim) lifecycle(c *container, now time.Time) []int {
	switch {
	case c.State == "running" && now.Sub(c.Started) >= workerRunFor && now.Sub(s.start) >= workerRunFor:
		pids := c.pids()
		c.State = "exited"
		c.ExitCode = 137
		c.Pid = 0
		c.DownSince = now
		c.CPUNow, c.MemNow, c.PidsNow = 0, 0, 0
		s.clearStats(c)
		s.d.Set(c.docker(), "die")
		s.emitNetworks(c, "disconnect")
		return pids
	case c.State == "exited" && !c.DownSince.IsZero() && now.Sub(c.DownSince) >= workerDownFor:
		c.State = "running"
		c.ExitCode = 0
		c.Started = now
		c.Restarts++
		c.Pid = s.allocPid()
		c.c = counters{}
		// The networks are connected before the process starts.
		s.emitNetworks(c, "connect")
		s.d.Set(c.docker(), "start")
	}
	return nil
}

// flipHealth changes the health status of all HealthFlips containers.
func (s *sim) flipHealth() {
	for _, c := range s.containers {
		if !c.HealthFlips || c.State != "running" {
			continue
		}
		if c.Health == "healthy" {
			c.Health = "unhealthy"
		} else {
			c.Health = "healthy"
		}
		s.d.Set(c.docker(), "health_status: "+c.Health)
	}
}
