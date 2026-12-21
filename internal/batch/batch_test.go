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
	lines := strings.Split(out.String(), "\n")
	want := []string{
		"dop 12:30:00 2 containers (1 running) CPU 2.3 of 8 cores MEM 6.0G/16G",
		"error: connection lost",
		"NAME STATE HEALTH CPU% CPU/LIMIT MEM MEM/LIMIT NET rx/tx DISK r/w PIDS",
		"▼ shop 1/1 up healthy 150% T 512M 2.0K/0 0/0 12",
		"└ web up 2h healthy 150% 75% of 2 T 512M 50% of 1.0G 2.0K/0 0/0 12",
		"▼ (standalone) 0/1 up",
		"└ old exited (2)",
		"", "",
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(want), out.String())
	}
	for i := range want {
		// Compare cell contents; column alignment is covered in package table.
		if got := strings.Join(strings.Fields(lines[i]), " "); got != want[i] {
			t.Errorf("line %d:\ngot  %q\nwant %q", i, got, want[i])
		}
		if strings.HasSuffix(lines[i], " ") {
			t.Errorf("line %d has trailing spaces", i)
		}
	}
}
