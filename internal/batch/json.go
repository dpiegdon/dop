package batch

import (
	"encoding/json"
	"io"
	"time"

	"github.com/dpiegdon/dop/internal/sample"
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
	CPUs       int      `json:"cpus"`
	CPUPercent *float64 `json:"cpu_percent,omitempty"`
	MemTotal   uint64   `json:"mem_total_bytes"`
	MemUsed    *uint64  `json:"mem_used_bytes,omitempty"`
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

	Memory *jsonMemory `json:"memory,omitempty"`
	PSI    *jsonPSI    `json:"psi,omitempty"`
}

// jsonMemory is the memory breakdown; SwapLimit is also absent when unset.
type jsonMemory struct {
	Current      *uint64           `json:"current_bytes,omitempty"`
	Peak         *uint64           `json:"peak_bytes,omitempty"`
	Anon         *uint64           `json:"anon_bytes,omitempty"`
	File         *uint64           `json:"file_bytes,omitempty"`
	ActiveFile   *uint64           `json:"active_file_bytes,omitempty"`
	InactiveFile *uint64           `json:"inactive_file_bytes,omitempty"`
	Shmem        *uint64           `json:"shmem_bytes,omitempty"`
	Kernel       *uint64           `json:"kernel_bytes,omitempty"`
	Sock         *uint64           `json:"sock_bytes,omitempty"`
	Swap         *uint64           `json:"swap_bytes,omitempty"`
	SwapLimit    *uint64           `json:"swap_limit_bytes,omitempty"`
	Events       *jsonMemoryEvents `json:"events,omitempty"`
}

type jsonMemoryEvents struct {
	Low     *uint64 `json:"low,omitempty"`
	High    *uint64 `json:"high,omitempty"`
	Max     *uint64 `json:"max,omitempty"`
	OOM     *uint64 `json:"oom,omitempty"`
	OOMKill *uint64 `json:"oom_kill,omitempty"`
}

type jsonPSI struct {
	CPU    *jsonPressure `json:"cpu,omitempty"`
	Memory *jsonPressure `json:"memory,omitempty"`
	IO     *jsonPressure `json:"io,omitempty"`
}

type jsonPressure struct {
	Some *jsonStall `json:"some,omitempty"`
	Full *jsonStall `json:"full,omitempty"`
}

// jsonStall holds percentages of time.
type jsonStall struct {
	Avg10  float64 `json:"avg10"`
	Avg60  float64 `json:"avg60"`
	Avg300 float64 `json:"avg300"`
}

// known returns nil for an unknown value.
func known(v sample.Value) *uint64 {
	if !v.OK {
		return nil
	}
	return &v.N
}

func memoryJSON(m *sample.Memory) *jsonMemory {
	if *m == (sample.Memory{}) {
		return nil
	}
	out := &jsonMemory{
		Current: known(m.Current), Peak: known(m.Peak), Anon: known(m.Anon), File: known(m.File),
		ActiveFile: known(m.ActiveFile), InactiveFile: known(m.InactiveFile), Shmem: known(m.Shmem),
		Kernel: known(m.Kernel), Sock: known(m.Sock), Swap: known(m.Swap),
	}
	if m.SwapLimit.N != sample.NoLimit {
		out.SwapLimit = known(m.SwapLimit)
	}
	if ev := &m.Events; *ev != (sample.MemoryEvents{}) {
		out.Events = &jsonMemoryEvents{
			Low: known(ev.Low), High: known(ev.High), Max: known(ev.Max), OOM: known(ev.OOM), OOMKill: known(ev.OOMKill),
		}
	}
	return out
}

func psiJSON(p *sample.PSI) *jsonPSI {
	if *p == (sample.PSI{}) {
		return nil
	}
	return &jsonPSI{CPU: pressureJSON(p.CPU), Memory: pressureJSON(p.Memory), IO: pressureJSON(p.IO)}
}

func pressureJSON(p sample.Pressure) *jsonPressure {
	if p == (sample.Pressure{}) {
		return nil
	}
	return &jsonPressure{Some: stallJSON(p.Some), Full: stallJSON(p.Full)}
}

func stallJSON(st sample.Stall) *jsonStall {
	if !st.OK {
		return nil
	}
	return &jsonStall{Avg10: st.Avg10, Avg60: st.Avg60, Avg300: st.Avg300}
}

// WriteJSON prints one snapshot as a single line of JSON. opts selects and
// orders the containers as in the table; grouping does not apply.
func WriteJSON(w io.Writer, snap table.Snapshot, opts table.Options) error {
	opts.Flat = true
	out := jsonSnapshot{
		Time:       snap.Time,
		Host:       jsonHost{CPUs: snap.Host.CPUs, MemTotal: snap.Host.MemTotal},
		Containers: []jsonContainer{},
	}
	if !snap.Fallback { // the stats API knows neither host usage nor OOM kills
		out.Host.CPUPercent, out.Host.MemUsed = &snap.Host.CPUPercent, &snap.Host.MemUsed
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
			jc.MemUsage, jc.Pids = &m.MemUsage, &m.Pids
			if !snap.Fallback {
				jc.OOMKills = &m.OOMKills
			}
			jc.CPULimit, jc.MemLimit, jc.PidsLimit = m.CPULimit, m.MemLimit, m.PidsLimit
			cpu := m.CPUTime.Seconds()
			jc.CPUSeconds, jc.DiskReadBytes, jc.DiskWriteBytes = &cpu, &m.DiskReadBytes, &m.DiskWriteBytes
			jc.Memory, jc.PSI = memoryJSON(&m.Memory), psiJSON(&m.PSI)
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
