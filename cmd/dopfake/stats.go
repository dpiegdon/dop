package main

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// topTitles are the columns of the fake daemon's process lists.
var topTitles = []string{"PID", "PPID", "UID", "STAT", "NLWP", "RSS", "COMMAND"}

// publishStats updates what the stats and top endpoints report for a running
// container.
func (s *sim) publishStats(c *container, now time.Time) {
	s.d.SetStats(c.ID, c.stats(now))
	var rows [][]string
	for _, p := range c.processes(s.boot) {
		rows = append(rows, p.topRow())
	}
	s.d.SetTop(c.ID, topTitles, rows)
}

// clearStats removes the stats and process list of a stopped container.
func (s *sim) clearStats(c *container) {
	s.d.SetStats(c.ID, nil)
	s.d.SetTop(c.ID, nil, nil)
}

// stats returns the container's stats document as the daemon would build it
// from the cgroup files, so it is rounded like those.
func (c *container) stats(now time.Time) map[string]any {
	k := c.c
	user, sys := uint64(k.UserUsec), uint64(k.SystemUsec)
	mem := c.memUsage()
	memLimit := uint64(hostMemTotal)
	if c.MemLimit > 0 {
		memLimit = uint64(c.MemLimit)
	}
	pidsLimit := uint64(math.MaxUint64) // unlimited
	if c.PidsLimit > 0 {
		pidsLimit = c.PidsLimit
	}
	var blkio []map[string]any
	for _, d := range c.disks() {
		blkio = append(blkio,
			map[string]any{"major": d.Major, "minor": d.Minor, "op": "read", "value": d.RBytes},
			map[string]any{"major": d.Major, "minor": d.Minor, "op": "write", "value": d.WBytes})
	}
	doc := map[string]any{
		"id":   c.ID,
		"name": "/" + c.Name,
		"read": now.UTC().Format(time.RFC3339Nano),
		"cpu_stats": map[string]any{
			"cpu_usage": map[string]any{
				"total_usage":         (user + sys) * 1000,
				"usage_in_usermode":   user * 1000,
				"usage_in_kernelmode": sys * 1000,
			},
			"online_cpus": hostCPUs,
			"throttling_data": map[string]any{
				"periods":           uint64(k.NrPeriods),
				"throttled_periods": uint64(k.NrThrottled),
				"throttled_time":    uint64(k.ThrottledUsec) * 1000,
			},
		},
		"memory_stats": map[string]any{
			"usage": mem.Current,
			"limit": memLimit,
			"stats": map[string]any{
				"anon":          mem.Anon,
				"file":          mem.File,
				"active_file":   mem.ActiveFile,
				"inactive_file": mem.InactiveFile,
			},
		},
		"pids_stats":  map[string]any{"current": c.PidsNow, "limit": pidsLimit},
		"blkio_stats": map[string]any{"io_service_bytes_recursive": blkio},
	}
	// The daemon reports no networks in host network mode.
	if c.NetworkMode != "host" {
		doc["networks"] = map[string]any{"eth0": map[string]any{
			"rx_bytes": uint64(k.RxBytes), "rx_packets": uint64(k.RxPk),
			"tx_bytes": uint64(k.TxBytes), "tx_packets": uint64(k.TxPk),
		}}
	}
	return doc
}

// topRow formats the process for topTitles.
func (p process) topRow() []string {
	stat := p.State[:1]
	if p.NSpid == 1 {
		stat += "s" // session leader
	}
	if p.NumThreads > 1 {
		stat += "l"
	}
	return []string{
		strconv.Itoa(p.Pid), strconv.Itoa(p.PPid), strconv.Itoa(p.UID), stat,
		strconv.Itoa(p.NumThreads), strconv.FormatUint(p.RSS*pageSize/kib, 10),
		strings.Join(p.Args, " "),
	}
}
