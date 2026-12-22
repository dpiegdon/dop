package batch

import (
	"encoding/json"
	"io"
	"time"

	"github.com/dpiegdon/dop/internal/table"
)

// jsonSnapshot is the JSON form of one snapshot. Rates are absent from the
// first reading of a container, limits when none is set. Totals count since
// the container started.
type jsonSnapshot struct {
	Time       time.Time       `json:"time"`
	Error      string          `json:"error,omitempty"`
	Host       jsonHost        `json:"host"`
	Containers []jsonContainer `json:"containers"`
}

type jsonHost struct {
	CPUs       int     `json:"cpus"`
	CPUPercent float64 `json:"cpu_percent"`
	MemTotal   uint64  `json:"mem_total_bytes"`
	MemUsed    uint64  `json:"mem_used_bytes"`
}

// jsonPort is a published port.
type jsonPort struct {
	HostIP        string `json:"host_ip"`
	HostPort      int    `json:"host_port"`
	ContainerPort int    `json:"container_port"`
	Proto         string `json:"proto"`
	Reachable     bool   `json:"reachable"`
}

type jsonContainer struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Project      string     `json:"project,omitempty"`
	Service      string     `json:"service,omitempty"`
	Image        string     `json:"image"`
	State        string     `json:"state"`
	Health       string     `json:"health,omitempty"`
	ExitCode     *int       `json:"exit_code,omitempty"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	RestartCount int        `json:"restart_count"`
	Ports        []jsonPort `json:"ports,omitempty"`

	CPUPercent    *float64 `json:"cpu_percent,omitempty"`
	CPULimit      float64  `json:"cpu_limit_cores,omitempty"`
	Throttled     *uint64  `json:"throttled_periods,omitempty"`
	MemUsage      *uint64  `json:"mem_usage_bytes,omitempty"`
	MemLimit      uint64   `json:"mem_limit_bytes,omitempty"`
	OOMKills      *uint64  `json:"oom_kills,omitempty"`
	Pids          *uint64  `json:"pids,omitempty"`
	PidsLimit     uint64   `json:"pids_limit,omitempty"`
	NetRxRate     *float64 `json:"net_rx_bytes_per_sec,omitempty"`
	NetTxRate     *float64 `json:"net_tx_bytes_per_sec,omitempty"`
	DiskReadRate  *float64 `json:"disk_read_bytes_per_sec,omitempty"`
	DiskWriteRate *float64 `json:"disk_write_bytes_per_sec,omitempty"`

	CPUSeconds     *float64 `json:"cpu_seconds,omitempty"`
	NetRxBytes     *uint64  `json:"net_rx_bytes,omitempty"`
	NetTxBytes     *uint64  `json:"net_tx_bytes,omitempty"`
	DiskReadBytes  *uint64  `json:"disk_read_bytes,omitempty"`
	DiskWriteBytes *uint64  `json:"disk_write_bytes,omitempty"`
}

// WriteJSON prints one snapshot as a single line of JSON. opts selects and
// orders the containers as in the table; grouping does not apply.
func WriteJSON(w io.Writer, snap table.Snapshot, opts table.Options) error {
	opts.Flat = true
	out := jsonSnapshot{
		Time: snap.Time,
		Host: jsonHost{
			CPUs: snap.Host.CPUs, CPUPercent: snap.Host.CPUPercent,
			MemTotal: snap.Host.MemTotal, MemUsed: snap.Host.MemUsed,
		},
		Containers: []jsonContainer{},
	}
	if snap.Err != nil {
		out.Error = snap.Err.Error()
	}
	for _, r := range table.Build(snap, opts) {
		c, m := r.Container, r.Metrics
		jc := jsonContainer{
			ID: c.ID, Name: c.Name, Project: c.Project(), Service: c.Service(), Image: c.Image,
			State: c.State, Health: c.Health, RestartCount: c.RestartCount,
		}
		for _, p := range c.Ports {
			if p.HostPort != 0 {
				jc.Ports = append(jc.Ports, jsonPort{p.HostIP, p.HostPort, p.ContainerPort, p.Proto, p.Reachable()})
			}
		}
		if c.Running() {
			jc.StartedAt = &c.StartedAt
		} else {
			jc.ExitCode = &c.ExitCode
		}
		if m.OK {
			jc.MemUsage, jc.Pids, jc.OOMKills = &m.MemUsage, &m.Pids, &m.OOMKills
			jc.CPULimit, jc.MemLimit, jc.PidsLimit = m.CPULimit, m.MemLimit, m.PidsLimit
			cpu := m.CPUTime.Seconds()
			jc.CPUSeconds, jc.DiskReadBytes, jc.DiskWriteBytes = &cpu, &m.DiskReadBytes, &m.DiskWriteBytes
			if m.NetOK {
				jc.NetRxBytes, jc.NetTxBytes = &m.NetRxBytes, &m.NetTxBytes
			}
			if m.HasRates {
				jc.CPUPercent, jc.Throttled = &m.CPUPercent, &m.Throttled
				jc.DiskReadRate, jc.DiskWriteRate = &m.DiskRead, &m.DiskWrite
				if m.NetOK {
					jc.NetRxRate, jc.NetTxRate = &m.NetRx, &m.NetTx
				}
			}
		}
		out.Containers = append(out.Containers, jc)
	}
	return json.NewEncoder(w).Encode(out)
}
