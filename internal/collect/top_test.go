package collect

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
	"github.com/dpiegdon/dop/internal/statsapi"
	"github.com/dpiegdon/dop/internal/table"
)

// Listing processes makes the daemon emit a "top" event, which must not
// cause the next snapshot.
func TestProcessListDoesNotRetrigger(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := fakedocker.New()
	d.SetInfo(8, 1<<30)
	go d.Serve(l)
	t.Cleanup(d.Close)
	d.Set(fakedocker.Container{ID: "a", Name: "a", State: "running", Pid: 1}, "")
	d.SetTop("a", []string{"PID", "CMD"}, [][]string{{"1", "sh"}})

	client, err := docker.NewClient("unix://" + sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := docker.NewStore(client)
	if err := store.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	go store.Run(ctx)

	c := New(store, statsapi.New(client))
	c.SetFocus("a")
	go c.Run(ctx, time.Hour, func(table.Snapshot) {})
	const path = "/containers/a/top"
	deadline := time.Now().Add(5 * time.Second)
	for d.Requests(path) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // the snapshots that follow start-up
	before := d.Requests(path)
	time.Sleep(500 * time.Millisecond)
	if n := d.Requests(path); before == 0 || n != before {
		t.Errorf("process lists went from %d to %d in 500 ms at an interval of 1 h", before, n)
	}
}
