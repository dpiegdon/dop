package batch

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/table"
)

func TestWrite(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 30, 0, 0, time.UTC)
	snap := table.Snapshot{
		Time: now,
		Host: sample.Host{CPUs: 8, CPUPercent: 230, MemTotal: 16 << 30, MemUsed: 6 << 30},
		Err:  errors.New("connection lost"),
		Entries: []table.Entry{
			{
				C: &docker.Container{
					ID: "a", Name: "shop-web-1", State: "running", Health: "healthy", StartedAt: now.Add(-2 * time.Hour),
					Labels: map[string]string{docker.LabelProject: "shop", docker.LabelService: "web", docker.LabelNumber: "1"},
				},
				M: sample.Metrics{
					OK: true, HasRates: true, CPUPercent: 150, CPULimit: 2, Throttled: 3,
					MemUsage: 512 << 20, MemLimit: 1 << 30, Pids: 12, NetOK: true, NetRx: 2048,
				},
			},
			{C: &docker.Container{ID: "b", Name: "old", State: "exited", ExitCode: 2}},
		},
	}
	var out strings.Builder
	if err := Write(&out, snap, table.Options{}); err != nil {
		t.Fatal(err)
	}
	checkLines(t, out.String(), []string{
		"dop 12:30:00 2 containers (1 running) CPU 2.3 of 8 cores MEM 6.0G/16G",
		"error: connection lost",
		"NAME STATE HEALTH CPU% CPU/LIMIT MEM MEM/LIMIT NET rx/tx DISK r/w PSI PIDS PUB",
		"▼ shop 1/1 up healthy 150% T 512M 2.0K/0 0/0 12",
		"└ web up 2h healthy 150% 75% of 2 T 512M 50% of 1.0G 2.0K/0 0/0 12",
		"▼ (standalone) 0/1 up",
		"└ old exited (2)",
		"", "",
	})
}

// checkLines compares the lines of out with runs of spaces collapsed; column
// alignment is covered in package table.
func checkLines(t *testing.T, out string, want []string) {
	t.Helper()
	lines := strings.Split(out, "\n")
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(want), out)
	}
	for i := range want {
		if got := strings.Join(strings.Fields(lines[i]), " "); got != want[i] {
			t.Errorf("line %d:\ngot  %q\nwant %q", i, got, want[i])
		}
		if strings.HasSuffix(lines[i], " ") {
			t.Errorf("line %d has trailing spaces", i)
		}
	}
}

func TestWriteJSON(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 30, 0, 0, time.UTC)
	snap := table.Snapshot{
		Time: now,
		Host: sample.Host{CPUs: 8, CPUPercent: 230, MemTotal: 16 << 30, MemUsed: 6 << 30},
		Entries: []table.Entry{
			{
				C: &docker.Container{
					ID: "a", Name: "shop-web-1", Image: "nginx", State: "running", Health: "healthy", StartedAt: now.Add(-2 * time.Hour),
					Labels: map[string]string{docker.LabelProject: "shop", docker.LabelService: "web"},
				},
				M: sample.Metrics{
					OK: true, HasRates: true, CPUPercent: 150, CPULimit: 2, MemUsage: 512, Pids: 12, NetOK: true, NetRx: 2048,
					CPUTime: 2500 * time.Millisecond, NetRxBytes: 10, NetTxBytes: 20, DiskReadBytes: 30, DiskWriteBytes: 40,
				},
			},
			{C: &docker.Container{ID: "b", Name: "fresh", Image: "x", State: "running", StartedAt: now}, M: sample.Metrics{OK: true, MemUsage: 7, CPUTime: time.Millisecond}},
			{C: &docker.Container{ID: "c", Name: "old", Image: "x", State: "exited", ExitCode: 2}},
		},
	}
	var out strings.Builder
	if err := WriteJSON(&out, snap, table.Options{Sort: table.SortCPU}); err != nil {
		t.Fatal(err)
	}
	want := `{"time":"2026-01-10T12:30:00Z","host":{"cpus":8,"cpu_percent":230,"mem_total_bytes":17179869184,"mem_used_bytes":6442450944},"containers":[` +
		`{"id":"a","name":"shop-web-1","project":"shop","service":"web","image":"nginx","state":"running","health":"healthy","started_at":"2026-01-10T10:30:00Z","restart_count":0,` +
		`"cpu_percent":150,"cpu_limit_cores":2,"throttled_periods":0,"mem_usage_bytes":512,"oom_kills":0,"pids":12,"net_rx_bytes_per_sec":2048,"net_tx_bytes_per_sec":0,"disk_read_bytes_per_sec":0,"disk_write_bytes_per_sec":0,` +
		`"cpu_seconds":2.5,"net_rx_bytes":10,"net_tx_bytes":20,"disk_read_bytes":30,"disk_write_bytes":40},` +
		`{"id":"b","name":"fresh","image":"x","state":"running","started_at":"2026-01-10T12:30:00Z","restart_count":0,"mem_usage_bytes":7,"oom_kills":0,"pids":0,` +
		`"cpu_seconds":0.001,"disk_read_bytes":0,"disk_write_bytes":0},` +
		`{"id":"c","name":"old","image":"x","state":"exited","exit_code":2,"restart_count":0}]}` + "\n"
	if out.String() != want {
		t.Errorf("got  %s\nwant %s", out.String(), want)
	}
}

func TestWriteJSONMemoryAndPSI(t *testing.T) {
	known := func(n uint64) sample.Value { return sample.Value{N: n, OK: true} }
	entry := func(name string, m sample.Metrics) table.Entry {
		m.OK = true
		return table.Entry{C: &docker.Container{ID: name, Name: name, State: "running"}, M: m}
	}
	snap := table.Snapshot{Entries: []table.Entry{
		entry("a", sample.Metrics{
			Memory: sample.Memory{Current: known(100), Anon: known(80), Sock: known(0), Swap: known(5), SwapLimit: known(sample.NoLimit),
				Events: sample.MemoryEvents{Max: known(3), OOMKill: known(0)}},
			PSI: sample.PSI{
				CPU:    sample.Pressure{Some: sample.Stall{OK: true, Avg10: 12.34, Avg60: 8, Avg300: 2, TotalUsec: 99}},
				Memory: sample.Pressure{Some: sample.Stall{OK: true}, Full: sample.Stall{OK: true, Avg60: 1}},
			},
		}),
		entry("b", sample.Metrics{Memory: sample.Memory{SwapLimit: known(0)}}),
		entry("c", sample.Metrics{}),
	}}
	var out strings.Builder
	if err := WriteJSON(&out, snap, table.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"disk_write_bytes":0,"memory":{"current_bytes":100,"anon_bytes":80,"sock_bytes":0,"swap_bytes":5,"events":{"max":3,"oom_kill":0}},` +
			`"psi":{"cpu":{"some":{"avg10":12.34,"avg60":8,"avg300":2}},` +
			`"memory":{"some":{"avg10":0,"avg60":0,"avg300":0},"full":{"avg10":0,"avg60":1,"avg300":0}}}}`,
		`"disk_write_bytes":0,"memory":{"swap_limit_bytes":0}}`,
		`"disk_write_bytes":0}]`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %s in %s", want, out.String())
		}
	}
}
