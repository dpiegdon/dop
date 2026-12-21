package docker_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
)

func TestStatsParsing(t *testing.T) {
	read := time.Date(2026, 1, 10, 12, 0, 0, 123456789, time.UTC)
	tests := []struct {
		name string
		doc  string
		want docker.Stats
	}{
		{
			name: "full",
			doc: `{"read":"2026-01-10T12:00:00.123456789Z",
				"cpu_stats":{"cpu_usage":{"total_usage":5000},"system_cpu_usage":9,"online_cpus":8,
					"throttling_data":{"periods":10,"throttled_periods":3,"throttled_time":7}},
				"memory_stats":{"usage":1000,"limit":4096,"stats":{"inactive_file":300,"anon":1}},
				"pids_stats":{"current":12,"limit":100},
				"blkio_stats":{"io_service_bytes_recursive":[
					{"major":8,"minor":0,"op":"read","value":10},{"major":8,"minor":0,"op":"write","value":20},
					{"major":8,"minor":16,"op":"Read","value":1},{"major":8,"minor":16,"op":"WRITE","value":2},
					{"major":8,"minor":16,"op":"Total","value":99}]},
				"networks":{"eth0":{"rx_bytes":100,"tx_bytes":200},"eth1":{"rx_bytes":1,"tx_bytes":2}}}`,
			want: docker.Stats{
				Read: read, CPUUsage: 5000, OnlineCPUs: 8, Throttled: 3,
				MemUsage: 700, MemLimit: 4096, Pids: 12, PidsLimit: 100,
				DiskRead: 11, DiskWrite: 22, NetOK: true, NetRx: 101, NetTx: 202,
			},
		},
		{name: "empty", doc: `{}`},
		{name: "null document", doc: `null`},
		{
			name: "null sections",
			doc: `{"read":null,"cpu_stats":null,"memory_stats":null,"pids_stats":null,
				"blkio_stats":null,"networks":null}`,
		},
		{
			name: "null leaves",
			doc: `{"read":"","cpu_stats":{"cpu_usage":null,"throttling_data":null},
				"memory_stats":{"usage":5,"stats":null},"pids_stats":{"current":2,"limit":null},
				"blkio_stats":{"io_service_bytes_recursive":null},"networks":{"eth0":null}}`,
			want: docker.Stats{MemUsage: 5, Pids: 2, NetOK: true},
		},
		{
			name: "cgroup v1 memory",
			doc:  `{"memory_stats":{"usage":1000,"stats":{"cache":500,"inactive_file":1,"total_inactive_file":400}}}`,
			want: docker.Stats{MemUsage: 600},
		},
		{
			name: "cache only",
			doc:  `{"memory_stats":{"usage":1000,"stats":{"cache":250}}}`,
			want: docker.Stats{MemUsage: 750},
		},
		{
			name: "more cache than usage",
			doc:  `{"memory_stats":{"usage":1000,"stats":{"inactive_file":1001}}}`,
		},
		{
			name: "largest pids limit",
			doc:  `{"pids_stats":{"current":1,"limit":18446744073709551615}}`,
			want: docker.Stats{Pids: 1},
		},
		{
			name: "smallest unlimited pids limit",
			doc:  `{"pids_stats":{"current":1,"limit":4611686018427387904}}`,
			want: docker.Stats{Pids: 1},
		},
	}
	d, c := startFake(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d.SetStats("abc", json.RawMessage(tt.doc))
			got, err := c.Stats(context.Background(), "abc")
			if err != nil {
				t.Fatal(err)
			}
			if *got != tt.want {
				t.Errorf("got  %+v\nwant %+v", *got, tt.want)
			}
		})
	}
}

func TestStatsErrors(t *testing.T) {
	d, c := startFake(t)
	_, err := c.Stats(context.Background(), "nope")
	var status *docker.StatusError
	if !errors.As(err, &status) || status.Code != 404 || status.Message != "No such container: nope" {
		t.Errorf("unknown container: got error %v", err)
	}
	d.SetStats("abc", []string{"not", "an", "object"})
	if _, err := c.Stats(context.Background(), "abc"); err == nil {
		t.Error("expected an error for a malformed document")
	}
}

func TestInfo(t *testing.T) {
	d, c := startFake(t)
	if _, err := c.Info(context.Background()); err == nil {
		t.Error("expected an error while /info fails")
	}
	d.SetInfo(8, 32<<30)
	got, err := c.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := (docker.Info{NCPU: 8, MemTotal: 32 << 30}); *got != want {
		t.Errorf("got %+v, want %+v", *got, want)
	}
}

func TestTop(t *testing.T) {
	d, c := startFake(t)
	wantTitles := []string{"PID", "COMMAND"}
	wantRows := [][]string{{"1", "sleep 10"}, {"2", "sh"}}
	d.SetTop("abc", wantTitles, wantRows)
	titles, rows, err := c.Top(context.Background(), "abc", "-eo pid,args")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(titles, wantTitles) || !reflect.DeepEqual(rows, wantRows) {
		t.Errorf("got %q %q", titles, rows)
	}
	if got := d.TopArgs("abc"); got != "-eo pid,args" {
		t.Errorf("daemon got ps_args %q", got)
	}
	if _, _, err := c.Top(context.Background(), "nope", ""); err == nil {
		t.Error("expected an error for an unknown container")
	}
}
