package sample

import (
	"bytes"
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
	for len(data) > 0 {
		var line []byte
		line, data = nextLine(data)
		if p, ok := bytes.CutPrefix(line, []byte("0::")); ok {
			path = string(bytes.TrimSpace(p))
			break
		}
	}
	path = containerCgroupPath(path, t.ID)
	// The root cgroup would make the container look like the whole host.
	if path == "" || path == "/" || !strings.HasPrefix(path, "/") {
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
		m.MemUsage, _ = parseUint(data)
	}
	if !c.cpuOK && !memOK {
		return false
	}
	if m.MemUsage > 0 {
		if data, err := s.r.read(filepath.Join(dir, "memory.stat")); err == nil {
			inactive, _ := keyedValue(data, "inactive_file")
			if inactive >= m.MemUsage {
				m.MemUsage = 0
			} else {
				m.MemUsage -= inactive
			}
		}
	}

	if data, err := s.r.read(filepath.Join(dir, "cpu.max")); err == nil {
		m.CPULimit = parseCPUMax(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "memory.max")); err == nil {
		m.MemLimit = parseLimit(data)
	}
	if data, err := s.r.read(filepath.Join(dir, "memory.events")); err == nil {
		m.OOMKills, _ = keyedValue(data, "oom_kill")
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
	m.OK = true
	return true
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
	for len(data) > 0 {
		var line []byte
		line, data = nextLine(data)
		_, line = nextField(line) // device MAJ:MIN
		for len(line) > 0 {
			var f []byte
			f, line = nextField(line)
			k, v, ok := bytes.Cut(f, []byte("="))
			if !ok {
				continue
			}
			switch string(k) {
			case "rbytes":
				n, _ := parseUint(v)
				rbytes += n
			case "wbytes":
				n, _ := parseUint(v)
				wbytes += n
			}
		}
	}
	return rbytes, wbytes
}

// readNetDev sums rx and tx bytes over all interfaces but lo from
// /proc/PID/net/dev.
func (s *Sampler) readNetDev(pid int) (rx, tx uint64, ok bool) {
	if pid <= 0 {
		return 0, 0, false
	}
	data, err := s.r.read(filepath.Join(s.cfg.ProcRoot, strconv.Itoa(pid), "net", "dev"))
	if err != nil {
		return 0, 0, false
	}
	parseNetDev(data, func(name []byte, r, t uint64) {
		if string(name) != "lo" {
			rx += r
			tx += t
		}
	})
	return rx, tx, true
}

// parseNetDev calls fn with the byte counters of every interface in data,
// which has the format of /proc/net/dev.
func parseNetDev(data []byte, fn func(name []byte, rx, tx uint64)) {
	_, data = nextLine(data) // two header lines
	_, data = nextLine(data)
	for len(data) > 0 {
		var line []byte
		line, data = nextLine(data)
		name, rest, found := bytes.Cut(line, []byte(":"))
		if !found {
			continue
		}
		// Fields: 8 receive counters, then 8 transmit counters.
		var f []byte
		var vals [9]uint64
		n := 0
		for n < len(vals) {
			f, rest = nextField(rest)
			if len(f) == 0 {
				break
			}
			vals[n], _ = parseUint(f)
			n++
		}
		if n == len(vals) {
			fn(bytes.TrimSpace(name), vals[0], vals[8])
		}
	}
}
