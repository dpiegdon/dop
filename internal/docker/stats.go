package docker

import (
	"context"
	"net/url"
	"strings"
	"time"
)

// noPidsLimit is the value from which a reported pids limit means
// "unlimited"; daemons report such limits as a huge number.
const noPidsLimit = 1 << 62

// Stats is one reading of a container's counters from the stats API.
type Stats struct {
	Read       time.Time // when the daemon took the reading, zero if unknown
	CPUUsage   uint64    // total CPU time in nanoseconds
	OnlineCPUs int
	Throttled  uint64 // throttled periods, cumulative

	MemUsage uint64 // bytes, without inactive page cache
	MemLimit uint64 // bytes, as reported: host memory when no limit is set

	Pids      uint64
	PidsLimit uint64 // 0 for none

	DiskRead  uint64 // bytes, cumulative
	DiskWrite uint64

	// NetOK is false when the daemon reports no networks, as in host
	// network mode.
	NetOK bool
	NetRx uint64 // bytes, cumulative over all interfaces
	NetTx uint64
}

// statsJSON is the subset of the stats document dop reads.
type statsJSON struct {
	Read     string `json:"read"`
	CPUStats struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		OnlineCPUs     int `json:"online_cpus"`
		ThrottlingData struct {
			ThrottledPeriods uint64 `json:"throttled_periods"`
		} `json:"throttling_data"`
	} `json:"cpu_stats"`
	MemoryStats memoryJSON `json:"memory_stats"`
	PidsStats   struct {
		Current uint64 `json:"current"`
		Limit   uint64 `json:"limit"`
	} `json:"pids_stats"`
	BlkioStats struct {
		ServiceBytes []struct {
			Op    string `json:"op"`
			Value uint64 `json:"value"`
		} `json:"io_service_bytes_recursive"`
	} `json:"blkio_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
}

type memoryJSON struct {
	Usage uint64 `json:"usage"`
	Limit uint64 `json:"limit"`
	Stats struct {
		InactiveFile      *uint64 `json:"inactive_file"`
		TotalInactiveFile *uint64 `json:"total_inactive_file"`
		Cache             *uint64 `json:"cache"`
	} `json:"stats"`
}

// used returns the usage without reclaimable page cache, at least 0.
func (m *memoryJSON) used() uint64 {
	// cgroup v1 also has inactive_file, but there it excludes child
	// cgroups while usage includes them, so the v1-only total goes first.
	var cache uint64
	switch s := m.Stats; {
	case s.TotalInactiveFile != nil:
		cache = *s.TotalInactiveFile
	case s.InactiveFile != nil:
		cache = *s.InactiveFile
	case s.Cache != nil:
		cache = *s.Cache
	}
	if cache > m.Usage {
		return 0
	}
	return m.Usage - cache
}

// Stats returns a single reading of a container's resource counters. Parts
// missing from the daemon's answer are left zero; for a container that is not
// running that is all of them.
func (c *Client) Stats(ctx context.Context, id string) (*Stats, error) {
	var in statsJSON
	// one-shot keeps the daemon from waiting for a second reading to fill
	// in precpu_stats.
	query := url.Values{"stream": {"false"}, "one-shot": {"true"}}
	if err := c.getJSON(ctx, "/containers/"+url.PathEscape(id)+"/stats", query, &in); err != nil {
		return nil, err
	}
	st := &Stats{
		CPUUsage:   in.CPUStats.CPUUsage.TotalUsage,
		OnlineCPUs: in.CPUStats.OnlineCPUs,
		Throttled:  in.CPUStats.ThrottlingData.ThrottledPeriods,
		MemUsage:   in.MemoryStats.used(),
		MemLimit:   in.MemoryStats.Limit,
		Pids:       in.PidsStats.Current,
		PidsLimit:  in.PidsStats.Limit,
		NetOK:      in.Networks != nil,
	}
	if t, err := time.Parse(time.RFC3339Nano, in.Read); err == nil {
		st.Read = t
	}
	if st.PidsLimit >= noPidsLimit {
		st.PidsLimit = 0
	}
	for _, e := range in.BlkioStats.ServiceBytes {
		switch strings.ToLower(e.Op) {
		case "read":
			st.DiskRead += e.Value
		case "write":
			st.DiskWrite += e.Value
		}
	}
	for _, n := range in.Networks {
		st.NetRx += n.RxBytes
		st.NetTx += n.TxBytes
	}
	return st, nil
}

// Info describes the daemon's machine.
type Info struct {
	NCPU     int
	MemTotal uint64 // bytes
}

// Info returns the size of the machine the daemon runs on.
func (c *Client) Info(ctx context.Context) (*Info, error) {
	var in Info
	if err := c.getJSON(ctx, "/info", nil, &in); err != nil {
		return nil, err
	}
	return &in, nil
}

// Top lists a container's processes by having the daemon run ps with psArgs.
// Each row has one cell per title, the last holding the rest of the line.
func (c *Client) Top(ctx context.Context, id string, psArgs string) (titles []string, rows [][]string, err error) {
	var in struct {
		Titles    []string
		Processes [][]string
	}
	var query url.Values
	if psArgs != "" {
		query = url.Values{"ps_args": {psArgs}}
	}
	if err := c.getJSON(ctx, "/containers/"+url.PathEscape(id)+"/top", query, &in); err != nil {
		return nil, nil, err
	}
	return in.Titles, in.Processes, nil
}
