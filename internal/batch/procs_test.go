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

func TestWriteProcs(t *testing.T) {
	snap := table.Snapshot{
		Time:     time.Date(2026, 1, 10, 12, 30, 0, 0, time.UTC),
		Entries:  []table.Entry{{C: &docker.Container{ID: "a", Name: "web", State: "running"}}},
		ProcsFor: "a",
		ProcsOK:  true,
		Procs: []sample.Process{
			{Pid: 100, NSPid: 1, UID: 0, State: 'S', Comm: "tini", Cmdline: "tini -- web", Threads: 1, RSS: 1 << 20, HasRates: true, IOOK: true},
			{Pid: 101, PPid: 100, NSPid: 7, UID: 33, State: 'R', Comm: "web", Cmdline: "web serve", Threads: 4, RSS: 50 << 20, HasRates: true, CPUPercent: 42, IOOK: true, WriteRate: 2048},
			{Pid: 102, PPid: 100, UID: -1, State: 'Z', Comm: "job"},
		},
	}
	unreadable := snap
	unreadable.Procs, unreadable.ProcsOK = nil, false
	missing := unreadable
	missing.Entries = nil
	missing.ProcsOK = true
	failing := unreadable
	failing.Err = errors.New("connection lost")

	const header = "PID NSPID USER S CPU% RSS THR READ/s WRITE/s COMMAND"
	for _, tt := range []struct {
		name string
		snap table.Snapshot
		opts table.ProcOptions
		want []string
	}{
		{"flat", snap, table.ProcOptions{}, []string{
			"dop 12:30:00 web 3 processes",
			header,
			"101 7 33 R 42% 50M 4 0 2.0K web serve",
			"100 1 0 S 0% 1.0M 1 0 0 tini -- web",
			"102 Z 0 0 [job]",
			"", "",
		}},
		{"tree", snap, table.ProcOptions{Sort: table.ProcPID, Tree: true}, []string{
			"dop 12:30:00 web 3 processes",
			header,
			"100 1 0 S 0% 1.0M 1 0 0 tini -- web",
			"101 7 33 R 42% 50M 4 0 2.0K ├ web serve",
			"102 Z 0 0 └ [job]",
			"", "",
		}},
		{"unreadable", unreadable, table.ProcOptions{}, []string{
			"dop 12:30:00 web 0 processes", "process list not available", "", "",
		}},
		{"missing", missing, table.ProcOptions{}, []string{
			"dop 12:30:00 a 0 processes", "process list not available", "", "",
		}},
		{"daemon error", failing, table.ProcOptions{}, []string{
			"dop 12:30:00 web 0 processes", "error: connection lost", "process list not available", "", "",
		}},
	} {
		var out strings.Builder
		if err := WriteProcs(&out, tt.snap, tt.opts); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(out.String(), "\n")
		if len(lines) != len(tt.want) {
			t.Errorf("%s: got %d lines, want %d:\n%s", tt.name, len(lines), len(tt.want), out.String())
			continue
		}
		for i := range tt.want {
			if got := strings.Join(strings.Fields(lines[i]), " "); got != tt.want[i] {
				t.Errorf("%s: line %d:\ngot  %q\nwant %q", tt.name, i, got, tt.want[i])
			}
			if strings.HasSuffix(lines[i], " ") {
				t.Errorf("%s: line %d has trailing spaces", tt.name, i)
			}
		}
	}
}
