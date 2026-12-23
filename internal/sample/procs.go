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
	// userHZ is the unit of CPU times in /proc/PID/stat, independent of the
	// kernel's internal HZ.
	userHZ = 100

	// maxCmdline caps Process.Cmdline, in bytes.
	maxCmdline = 4096

	// maxTasks caps the threads listed per process.
	maxTasks = 1024
)

// processState remembers the processes of the one container that was last
// passed to Processes.
type processState struct {
	id    string
	pid   int                // init process
	procs map[int]*procState // by PID
	tasks map[int]*procState // threads by TID, when asked for
	users userState
}

// procState is what the sampler remembers about one process. Each process
// has its own baseline time because it may first appear in a call that is too
// early to move the baseline of the others.
type procState struct {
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

// procRates are the values derived from procCounters deltas.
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
	if t.Threads {
		s.tasks(now, procs)
	} else {
		s.procs.tasks = nil
	}
	users := s.procs.users.lookup(now, s.cfg.ProcRoot, t.Pid)
	for i := range procs {
		procs[i].User = users[procs[i].UID]
		procs[i].UserDenied = s.procs.users.denied
	}
	return procs, true
}

// processesIn lists the processes in the cgroup directory dir and its
// descendants, updating the per-process state.
func (s *Sampler) processesIn(now time.Time, dir string) []Process {
	pids := s.appendPids(nil, dir)
	slices.Sort(pids)
	pids = slices.Compact(pids)

	states := make(map[int]*procState, len(pids))
	out := make([]Process, 0, len(pids))
	for _, pid := range pids {
		p, startTime, cur, ok := s.readProcess(pid)
		if !ok {
			continue
		}
		st := s.procs.procs[pid]
		if st == nil || st.startTime != startTime {
			st = &procState{startTime: startTime, baseTime: now, base: cur}
		} else {
			st.update(now, cur)
		}
		states[pid] = st

		p.HasRates = st.lastHasRates
		p.CPUPercent = st.last.cpu
		p.StartTime = startTime
		p.CPUTimeOK = true
		p.CPUTime = time.Duration(cur.ticks) * (time.Second / userHZ)
		if p.IOOK {
			p.ReadRate = st.last.read
			p.WriteRate = st.last.write
			p.ReadBytes, p.WriteBytes = cur.rbytes, cur.wbytes
		}
		out = append(out, p)
	}
	s.procs.procs = states
	return out
}

// tasks fills in the threads of the processes that have several, ordered
// by thread ID.
func (s *Sampler) tasks(now time.Time, procs []Process) {
	states := map[int]*procState{}
	for i := range procs {
		p := &procs[i]
		if p.Threads < 2 {
			continue
		}
		dir := filepath.Join(s.cfg.ProcRoot, strconv.Itoa(p.Pid), "task")
		entries, _ := os.ReadDir(dir) // sorted by name; partial on error
		tids := make([]int, 0, len(entries))
		for _, e := range entries {
			if n, ok := parseUint([]byte(e.Name())); ok && n > 0 && n <= math.MaxInt32 {
				tids = append(tids, int(n))
			}
		}
		slices.Sort(tids)
		tids = tids[:min(len(tids), maxTasks)]
		for _, tid := range tids {
			data, err := s.r.read(filepath.Join(dir, strconv.Itoa(tid), "stat"))
			if err != nil {
				continue // gone
			}
			t := Process{Pid: tid, Thread: true, UID: -1}
			startTime, ticks, ok := parsePidStat(data, &t)
			if !ok {
				continue
			}
			t.PPid, t.Threads, t.RSS = p.Pid, 0, 0
			cur := procCounters{ticks: ticks}
			st := s.procs.tasks[tid]
			if st == nil || st.startTime != startTime {
				st = &procState{startTime: startTime, baseTime: now, base: cur}
			} else {
				st.update(now, cur)
			}
			states[tid] = st
			t.HasRates, t.CPUPercent = st.lastHasRates, st.last.cpu
			t.StartTime = startTime
			t.CPUTimeOK, t.CPUTime = true, time.Duration(ticks)*(time.Second/userHZ)
			p.Tasks = append(p.Tasks, t)
		}
	}
	s.procs.tasks = states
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

// appendPids appends the PIDs listed in dir and all its sub-cgroups. A
// process that moves between cgroups meanwhile may be listed twice.
func (s *Sampler) appendPids(pids []int, dir string) []int {
	// Reading fails in threaded sub-cgroups, whose processes are listed by
	// an ancestor.
	if data, err := s.r.read(filepath.Join(dir, "cgroup.procs")); err == nil {
		for line := range bytes.SplitSeq(data, []byte("\n")) {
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
	if data, err := s.r.readMax(filepath.Join(dir, "cmdline"), maxCmdline); err == nil {
		p.Cmdline = parseCmdline(data)
	}
	data, err = s.r.read(filepath.Join(dir, "io"))
	if p.IODenied = denied(err); err == nil {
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
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		key, rest := nextField(line)
		switch string(key) {
		case "Uid:": // real, effective, saved, filesystem
			_, rest = nextField(rest)
			f, _ := nextField(rest)
			if n, ok := parseUint(f); ok {
				uid = int(n)
			}
		case "NSpid:": // one per nested namespace, outermost first
			for f := range bytes.FieldsSeq(rest) {
				n, _ := parseUint(f)
				nsPid = int(n)
			}
		}
	}
	return uid, nsPid
}

// parseCmdline joins NUL-separated arguments with spaces, up to maxCmdline.
func parseCmdline(data []byte) string {
	data = bytes.TrimRight(data[:min(len(data), maxCmdline)], "\x00")
	return string(bytes.ReplaceAll(data, []byte{0}, []byte(" ")))
}
