package sample

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

const (
	// userHZ is the unit of CPU times in /proc/PID/stat. The kernel ABI
	// fixes it at 100 on all architectures Docker runs on, whatever the
	// kernel's internal HZ.
	userHZ = 100

	// maxCmdline caps Process.Cmdline, in bytes.
	maxCmdline = 4096
)

// processState remembers the processes of the one container that was last
// passed to Processes.
type processState struct {
	id    string
	pid   int // init process
	gen   uint64
	procs map[int]*procState
	users userState
}

// procState is what the sampler remembers about one process. Each process
// has its own baseline time because it may first appear in a call that is too
// early to move the baseline of the others.
type procState struct {
	gen       uint64 // last Processes call that saw this process
	startTime uint64 // tells a recycled PID from the original process

	baseTime time.Time
	base     procCounters

	last         procRates
	lastHasRates bool
}

// procCounters are the monotonic values of one process.
type procCounters struct {
	ticks uint64 // user plus system CPU time in userHZ

	ioOK   bool
	rbytes uint64
	wbytes uint64
}

type procRates struct {
	cpu   float64
	read  float64
	write float64
}

// Processes lists the processes of one container at time now, ordered by
// Pid. ok is false when the container's cgroup cannot be found. Rates are
// relative to earlier calls for the same container and init process; asking
// for another discards them.
func (s *Sampler) Processes(now time.Time, t Target) (procs []Process, ok bool) {
	if s.procs.id != t.ID || s.procs.pid != t.Pid {
		s.procs = processState{id: t.ID, pid: t.Pid}
	}
	dir := ""
	if st := s.containers[t.ID]; st != nil && st.pid == t.Pid {
		dir = st.dir
	}
	if dir == "" || !isDir(dir) {
		dir = s.resolveCgroup(t)
	}
	if dir == "" {
		s.procs.procs = nil
		return nil, false
	}
	procs = s.processesIn(now, dir)
	users := s.procs.users.lookup(now, s.cfg.ProcRoot, t.Pid)
	for i := range procs {
		procs[i].User = users[procs[i].UID]
	}
	return procs, true
}

// processesIn lists the processes in the cgroup directory dir and its
// descendants, updating the per-process state.
func (s *Sampler) processesIn(now time.Time, dir string) []Process {
	pids := s.appendPids(nil, dir)
	slices.Sort(pids)
	pids = slices.Compact(pids)

	if s.procs.procs == nil {
		s.procs.procs = make(map[int]*procState, len(pids))
	}
	s.procs.gen++
	out := make([]Process, 0, len(pids))
	for _, pid := range pids {
		p, startTime, cur, ok := s.readProcess(pid)
		if !ok {
			continue
		}
		st := s.procs.procs[pid]
		if st == nil || st.startTime != startTime {
			st = &procState{startTime: startTime, baseTime: now, base: cur}
			s.procs.procs[pid] = st
		} else {
			st.update(now, cur)
		}
		st.gen = s.procs.gen

		p.HasRates = st.lastHasRates
		p.CPUPercent = st.last.cpu
		if p.IOOK {
			p.ReadRate = st.last.read
			p.WriteRate = st.last.write
		}
		out = append(out, p)
	}
	for pid, st := range s.procs.procs {
		if st.gen != s.procs.gen {
			delete(s.procs.procs, pid)
		}
	}
	return out
}

// update computes rates from the baseline to cur and makes cur the new
// baseline, unless now is too close to the baseline.
func (st *procState) update(now time.Time, cur procCounters) {
	elapsed := now.Sub(st.baseTime)
	if elapsed < minInterval {
		return
	}
	secs := elapsed.Seconds()
	b := st.base
	r := procRates{cpu: counterRate(b.ticks, cur.ticks, secs) / userHZ * 100}
	if b.ioOK && cur.ioOK {
		r.read = counterRate(b.rbytes, cur.rbytes, secs)
		r.write = counterRate(b.wbytes, cur.wbytes, secs)
	}
	st.baseTime = now
	st.base = cur
	st.last = r
	st.lastHasRates = true
}

// counterRate is the increase per second, or 0 for a counter that went
// backwards.
func counterRate(prev, cur uint64, secs float64) float64 {
	if cur < prev {
		return 0
	}
	return float64(cur-prev) / secs
}

// appendPids appends the PIDs listed in dir and all its sub-cgroups. A
// process that moves between cgroups meanwhile may be listed twice.
func (s *Sampler) appendPids(pids []int, dir string) []int {
	// Reading fails in threaded sub-cgroups, whose processes are listed by
	// an ancestor.
	if data, err := s.r.read(filepath.Join(dir, "cgroup.procs")); err == nil {
		for len(data) > 0 {
			var line []byte
			line, data = nextLine(data)
			// The kernel lists processes outside our PID namespace as 0.
			if n, ok := parseUint(line); ok && n > 0 && n <= math.MaxInt32 {
				pids = append(pids, int(n))
			}
		}
	}
	// ReadDir returns what it could read even on error, e.g. when the
	// cgroup is being removed.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			pids = s.appendPids(pids, filepath.Join(dir, e.Name()))
		}
	}
	return pids
}

// readProcess reads everything but the rates of one process. ok is false
// when the process is gone or its stat file is malformed.
func (s *Sampler) readProcess(pid int) (p Process, startTime uint64, c procCounters, ok bool) {
	dir := filepath.Join(s.cfg.ProcRoot, strconv.Itoa(pid))

	data, err := s.r.read(filepath.Join(dir, "stat"))
	if err != nil {
		return Process{}, 0, procCounters{}, false
	}
	p.Pid = pid
	startTime, c.ticks, ok = parsePidStat(data, &p)
	if !ok {
		return Process{}, 0, procCounters{}, false
	}

	p.UID = -1
	if data, err := s.r.read(filepath.Join(dir, "status")); err == nil {
		p.UID, p.NSPid = parsePidStatus(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "cmdline")); err == nil {
		p.Cmdline = parseCmdline(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "io")); err == nil {
		var rok, wok bool
		c.rbytes, rok = keyedValue(data, "read_bytes:")
		c.wbytes, wok = keyedValue(data, "write_bytes:")
		c.ioOK = rok && wok
	}
	p.IOOK = c.ioOK
	return p, startTime, c, true
}

// parsePidStat fills p from the content of /proc/PID/stat and returns the
// start time and the CPU time, both in ticks.
func parsePidStat(data []byte, p *Process) (startTime, ticks uint64, ok bool) {
	// The command name is not escaped and may itself contain parentheses,
	// spaces and newlines.
	open := bytes.IndexByte(data, '(')
	end := bytes.LastIndexByte(data, ')')
	if open < 0 || end < open {
		return 0, 0, false
	}

	// Field numbers as in proc(5), where the state after comm is 3.
	const first, last = 3, 24
	var fields [last + 1][]byte
	rest := bytes.TrimSpace(data[end+1:])
	for i := first; i <= last; i++ {
		fields[i], rest = nextField(rest)
	}
	if len(fields[3]) != 1 {
		return 0, 0, false
	}
	ppid, ok1 := parseUint(fields[4])
	utime, ok2 := parseUint(fields[14])
	stime, ok3 := parseUint(fields[15])
	threads, ok4 := parseUint(fields[20])
	startTime, ok5 := parseUint(fields[22])
	rss, ok6 := parseUint(fields[24])
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
		return 0, 0, false
	}

	p.Comm = string(data[open+1 : end])
	p.State = fields[3][0]
	p.PPid = int(ppid)
	p.Threads = int(threads)
	p.RSS = rss * uint64(os.Getpagesize())
	return startTime, utime + stime, true
}

// parsePidStatus returns the effective UID, or -1, and the PID in the
// innermost PID namespace, or 0, from the content of /proc/PID/status.
func parsePidStatus(data []byte) (uid, nsPid int) {
	uid = -1
	for len(data) > 0 {
		var line []byte
		line, data = nextLine(data)
		key, rest := nextField(line)
		switch string(key) {
		case "Uid:": // real, effective, saved, filesystem
			_, rest = nextField(rest)
			f, _ := nextField(rest)
			if n, ok := parseUint(f); ok {
				uid = int(n)
			}
		case "NSpid:": // one per nested namespace, outermost first
			var f []byte
			for {
				var next []byte
				next, rest = nextField(rest)
				if len(next) == 0 {
					break
				}
				f = next
			}
			n, _ := parseUint(f)
			nsPid = int(n)
		}
	}
	return uid, nsPid
}

// parseCmdline joins NUL-separated arguments with spaces. It modifies data.
func parseCmdline(data []byte) string {
	data = bytes.TrimRight(data[:min(len(data), maxCmdline)], "\x00")
	for i, c := range data {
		if c == 0 {
			data[i] = ' '
		}
	}
	return string(data)
}
