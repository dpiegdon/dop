package sample

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// counters are the monotonic values that rates are computed from.
// The *OK flags say whether the source file was readable.
type counters struct {
	cpuOK     bool
	cpuUsec   uint64
	throttled uint64

	ioOK   bool
	rbytes uint64
	wbytes uint64

	netOK bool
	rx    uint64
	tx    uint64
}

// resolveCgroup finds the cgroup v2 directory of a container, or "".
func (s *Sampler) resolveCgroup(t Target) string {
	if t.Pid > 0 {
		if dir := s.cgroupFromProc(t); dir != "" {
			return dir
		}
	}
	if t.ID == "" || strings.ContainsAny(t.ID, "/\x00") || t.ID == "." || t.ID == ".." {
		return ""
	}
	for _, dir := range []string{
		filepath.Join(s.cfg.CgroupRoot, "system.slice", "docker-"+t.ID+".scope"),
		filepath.Join(s.cfg.CgroupRoot, "docker", t.ID),
	} {
		if isDir(dir) {
			return dir
		}
	}
	return ""
}

// cgroupFromProc reads the unified-hierarchy entry of /proc/PID/cgroup.
func (s *Sampler) cgroupFromProc(t Target) string {
	data, err := s.r.read(filepath.Join(s.cfg.ProcRoot, strconv.Itoa(t.Pid), "cgroup"))
	if err != nil {
		return ""
	}
	var path string
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if p, ok := bytes.CutPrefix(line, []byte("0::")); ok {
			path = string(bytes.TrimSpace(p))
			break
		}
	}
	path = containerCgroupPath(path, t.ID)
	// The root cgroup would make the container look like the whole host.
	if path == "/" || !strings.HasPrefix(path, "/") {
		return ""
	}
	dir := filepath.Join(s.cfg.CgroupRoot, filepath.Clean(path))
	if !isDir(dir) {
		return ""
	}
	return dir
}

// containerCgroupPath cuts path after the first component that contains id,
// so an init process living in a sub-cgroup maps to the container's cgroup.
func containerCgroupPath(path, id string) string {
	if id == "" {
		return path
	}
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if strings.Contains(p, id) {
			return strings.Join(parts[:i+1], "/")
		}
	}
	return path
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// readCgroup fills the absolute fields of m and the cgroup counters of c
// from dir. It reports false when neither cpu.stat nor memory.current is
// readable, which means dir is gone or not a usable cgroup.
func (s *Sampler) readCgroup(dir string, m *Metrics, c *counters) bool {
	*m = Metrics{}
	*c = counters{}

	if data, err := s.r.read(filepath.Join(dir, "cpu.stat")); err == nil {
		c.cpuOK = true
		c.cpuUsec, _ = keyedValue(data, "usage_usec")
		c.throttled, _ = keyedValue(data, "nr_throttled")
	}

	memOK := false
	if data, err := s.r.read(filepath.Join(dir, "memory.current")); err == nil {
		memOK = true
		m.Memory.Current = parseValue(data)
		m.MemUsage = m.Memory.Current.N
	}
	if !c.cpuOK && !memOK {
		return false
	}
	if data, err := s.r.read(filepath.Join(dir, "memory.stat")); err == nil {
		parseMemoryStat(data, &m.Memory)
		m.MemUsage -= min(m.Memory.InactiveFile.N, m.MemUsage)
	}
	if data, err := s.r.read(filepath.Join(dir, "memory.peak")); err == nil {
		m.Memory.Peak = parseValue(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "memory.swap.current")); err == nil {
		m.Memory.Swap = parseValue(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "memory.swap.max")); err == nil {
		m.Memory.SwapLimit = parseValue(data)
		if string(bytes.TrimSpace(data)) == "max" {
			m.Memory.SwapLimit = Value{NoLimit, true}
		}
	}

	if data, err := s.r.read(filepath.Join(dir, "cpu.max")); err == nil {
		m.CPULimit = parseCPUMax(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "memory.max")); err == nil {
		m.MemLimit = parseLimit(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "memory.events")); err == nil {
		parseMemoryEvents(data, &m.Memory.Events)
		m.OOMKills = m.Memory.Events.OOMKill.N
	}
	if data, err := s.r.read(filepath.Join(dir, "pids.current")); err == nil {
		m.Pids, _ = parseUint(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "pids.max")); err == nil {
		m.PidsLimit = parseLimit(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "io.stat")); err == nil {
		c.ioOK = true
		c.rbytes, c.wbytes = parseIOStat(data)
	}
	m.PSI.CPU = s.readPressure(dir, "cpu.pressure")
	m.PSI.Memory = s.readPressure(dir, "memory.pressure")
	m.PSI.IO = s.readPressure(dir, "io.pressure")
	m.OK = true
	return true
}

// parseMemoryStat fills the values of mem that memory.stat holds.
func parseMemoryStat(data []byte, mem *Memory) {
	var parts Value // sum of the kernel memory kinds, for kernels without the total
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		k, v := nextField(line)
		switch string(k) {
		case "anon":
			mem.Anon = parseValue(v)
		case "file":
			mem.File = parseValue(v)
		case "active_file":
			mem.ActiveFile = parseValue(v)
		case "inactive_file":
			mem.InactiveFile = parseValue(v)
		case "shmem":
			mem.Shmem = parseValue(v)
		case "sock":
			mem.Sock = parseValue(v)
		case "kernel":
			mem.Kernel = parseValue(v)
		case "kernel_stack", "pagetables", "percpu", "slab":
			if n := parseValue(v); n.OK {
				parts = Value{parts.N + n.N, true}
			}
		}
	}
	if !mem.Kernel.OK {
		mem.Kernel = parts
	}
}

// parseMemoryEvents parses memory.events.
func parseMemoryEvents(data []byte, ev *MemoryEvents) {
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		k, v := nextField(line)
		switch string(k) {
		case "low":
			ev.Low = parseValue(v)
		case "high":
			ev.High = parseValue(v)
		case "max":
			ev.Max = parseValue(v)
		case "oom":
			ev.OOM = parseValue(v)
		case "oom_kill":
			ev.OOMKill = parseValue(v)
		}
	}
}

// readPressure reads a pressure file. Without PSI the file is missing or
// reading it fails.
func (s *Sampler) readPressure(dir, name string) Pressure {
	data, err := s.r.read(filepath.Join(dir, name))
	if err != nil {
		return Pressure{}
	}
	return parsePressure(data)
}

// parsePressure parses the "some" and "full" lines of a pressure file.
func parsePressure(data []byte) Pressure {
	var p Pressure
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		k, rest := nextField(line)
		switch string(k) {
		case "some":
			p.Some = parseStall(rest)
		case "full":
			p.Full = parseStall(rest)
		}
	}
	return p
}

// parseStall parses "avg10=N avg60=N avg300=N total=N"; it is unknown
// unless all four are valid.
func parseStall(b []byte) Stall {
	var st Stall
	var ok10, ok60, ok300, okTotal bool
	for f := range bytes.FieldsSeq(b) {
		k, v, _ := bytes.Cut(f, []byte("="))
		switch string(k) {
		case "avg10":
			st.Avg10, ok10 = parsePercent(v)
		case "avg60":
			st.Avg60, ok60 = parsePercent(v)
		case "avg300":
			st.Avg300, ok300 = parsePercent(v)
		case "total":
			st.TotalUsec, okTotal = parseUint(v)
		}
	}
	if !ok10 || !ok60 || !ok300 || !okTotal {
		return Stall{}
	}
	st.OK = true
	return st
}

// parseCPUMax turns "QUOTA PERIOD" into cores; "max ..." or garbage is 0.
func parseCPUMax(data []byte) float64 {
	q, rest := nextField(data)
	p, _ := nextField(rest)
	quota, ok1 := parseUint(q)
	period, ok2 := parseUint(p)
	if !ok1 || !ok2 || period == 0 {
		return 0
	}
	return float64(quota) / float64(period)
}

// parseIOStat sums rbytes and wbytes over all devices.
func parseIOStat(data []byte) (rbytes, wbytes uint64) {
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		_, line = nextField(line) // device MAJ:MIN
		for f := range bytes.FieldsSeq(line) {
			k, v, _ := bytes.Cut(f, []byte("="))
			n, _ := parseUint(v)
			switch string(k) {
			case "rbytes":
				rbytes += n
			case "wbytes":
				wbytes += n
			}
		}
	}
	return rbytes, wbytes
}

// readNetDev sums rx and tx bytes over all interfaces but lo from
// /proc/PID/net/dev.
func (s *Sampler) readNetDev(pid int) (rx, tx uint64, err error) {
	if pid <= 0 {
		return 0, 0, fs.ErrNotExist
	}
	data, err := s.r.read(filepath.Join(s.cfg.ProcRoot, strconv.Itoa(pid), "net", "dev"))
	if err != nil {
		return 0, 0, err
	}
	parseNetDev(data, func(name []byte, r, t uint64) {
		if string(name) != "lo" {
			rx += r
			tx += t
		}
	})
	return rx, tx, nil
}

// denied reports whether err is a lack of permission.
func denied(err error) bool { return errors.Is(err, fs.ErrPermission) }

// parseNetDev calls fn with the byte counters of every interface in data,
// which has the format of /proc/net/dev.
func parseNetDev(data []byte, fn func(name []byte, rx, tx uint64)) {
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		name, rest, found := bytes.Cut(line, []byte(":"))
		f := bytes.Fields(rest)   // 8 receive counters, then 8 transmit counters
		if !found || len(f) < 9 { // the header lines have no colon
			continue
		}
		rx, _ := parseUint(f[0])
		tx, _ := parseUint(f[8])
		fn(bytes.TrimSpace(name), rx, tx)
	}
}
