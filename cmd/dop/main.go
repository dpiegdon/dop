// Command dop is a top-like monitor for Docker containers, grouped by
// compose project.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/batch"
	"github.com/dpiegdon/dop/internal/collect"
	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/statsapi"
	"github.com/dpiegdon/dop/internal/table"
	"github.com/dpiegdon/dop/internal/ui"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "dop:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		host       = flag.String("host", "", "Docker daemon: unix://PATH or tcp://HOST:PORT (default $DOCKER_HOST or "+docker.DefaultHost+")")
		interval   = flag.Duration("d", time.Second, "delay between updates")
		batchMode  = flag.Bool("b", false, "batch mode: print plain text instead of the interactive UI")
		iterations = flag.Int("n", 0, "batch mode: stop after this many updates (0 = run until interrupted)")
		jsonOut    = flag.Bool("json", false, "batch mode: print one JSON document per update")
		procsOf    = flag.String("c", "", "batch mode: list the processes of this container (name or ID prefix) instead of the container table")
		sortBy     = flag.String("s", "name", "sort by: name, cpu, mem, net, disk, pids")
		reverse    = flag.Bool("r", false, "reverse the sort order")
		flat       = flag.Bool("flat", false, "do not group containers by compose project")
		running    = flag.Bool("o", false, "show only running containers")
		filter     = flag.String("f", "", "show only containers whose name, project or image contains this text")
		source     = flag.String("source", "auto", "where metrics come from: cgroup (local cgroup v2 tree), api (Docker stats API), or auto")
		cgroupRoot = flag.String("cgroup-root", "", "cgroup v2 mount point (default /sys/fs/cgroup)")
		procRoot   = flag.String("proc-root", "", "proc mount point (default /proc)")
	)
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flag.Arg(0))
	}
	if *interval < 100*time.Millisecond {
		return fmt.Errorf("delay must be at least 100ms")
	}
	if (*jsonOut || *procsOf != "") && !*batchMode {
		return fmt.Errorf("-json and -c need batch mode (-b)")
	}
	if *jsonOut && *procsOf != "" {
		return fmt.Errorf("-json and -c cannot be combined")
	}
	key, ok := table.ParseSortKey(*sortBy)
	if !ok {
		return fmt.Errorf("unknown sort key %q", *sortBy)
	}
	opts := table.Options{Sort: key, Reverse: *reverse, Flat: *flat, RunningOnly: *running, Filter: *filter}

	client, err := docker.NewClient(*host)
	if err != nil {
		return err
	}
	metrics, err := newSource(*source, client, sample.Config{CgroupRoot: *cgroupRoot, ProcRoot: *procRoot})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store := docker.NewStore(client)
	// Fail early with a clear message instead of an empty table when the
	// daemon is not reachable at startup; later outages are retried.
	if err := store.Sync(ctx); err != nil {
		return fmt.Errorf("cannot reach docker at %s: %w", client.Host(), err)
	}
	go store.Run(ctx)

	collector := collect.New(store, metrics)
	if *batchMode {
		return runBatch(ctx, collector, store, *interval, *iterations, opts, *jsonOut, *procsOf)
	}

	deps := ui.Deps{
		SetFocus:        collector.SetFocus,
		Logs:            client.Logs,
		SetNetworkFocus: collector.SetNetworkFocus,
		InspectRaw: func(kind, id string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return client.InspectRaw(ctx, docker.Kind(kind), id)
		},
		RefreshVolumeSizes: func() {
			// Sizing volumes makes the daemon walk their contents,
			// so do it on demand and not more than once a minute.
			if store.VolumeSizesAge() > time.Minute {
				store.RefreshVolumeSizes(ctx)
			}
		},
	}
	program := tea.NewProgram(ui.New(opts, deps), tea.WithAltScreen(), tea.WithContext(ctx))
	go collector.Run(ctx, *interval, func(s table.Snapshot) { program.Send(ui.SnapshotMsg(s)) })
	_, err = program.Run()
	if ctx.Err() != nil {
		return nil // interrupted by a signal: a normal way to leave
	}
	return err
}

// newSource picks where metrics come from. The cgroup tree is cheaper and
// richer but only exists on the machine the daemon runs on.
func newSource(name string, client *docker.Client, cfg sample.Config) (collect.Source, error) {
	switch name {
	case "cgroup":
		return sample.New(cfg), nil
	case "api":
		return forced{statsapi.New(client)}, nil
	case "auto":
		if !client.Local() {
			return forced{statsapi.New(client)}, nil
		}
		return &collect.Auto{Primary: sample.New(cfg), Fallback: statsapi.New(client)}, nil
	}
	return nil, fmt.Errorf("unknown source %q: use auto, cgroup or api", name)
}

// forced marks a stats API source as the fallback it is, for display.
type forced struct{ *statsapi.Source }

func (forced) Fallen() bool { return true }

// runBatch prints snapshots as text or JSON. Rates need two readings, so
// the first reading is taken silently and output starts one interval later.
func runBatch(ctx context.Context, c *collect.Collector, store *docker.Store, interval time.Duration, iterations int, opts table.Options, jsonOut bool, procsOf string) error {
	if procsOf != "" {
		id, err := findContainer(store, procsOf)
		if err != nil {
			return err
		}
		c.SetFocus(id)
	}
	c.Snapshot(time.Now())
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for n := 0; iterations == 0 || n < iterations; n++ {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		snap := c.Snapshot(time.Now())
		var err error
		switch {
		case procsOf != "":
			err = batch.WriteProcs(os.Stdout, snap, table.ProcOptions{})
		case jsonOut:
			err = batch.WriteJSON(os.Stdout, snap, opts)
		default:
			err = batch.Write(os.Stdout, snap, opts)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// findContainer resolves a container name or ID prefix to its ID.
func findContainer(store *docker.Store, ref string) (string, error) {
	var matches []string
	for _, c := range store.Containers() {
		if c.Name == ref || c.ID == ref {
			return c.ID, nil
		}
		if strings.HasPrefix(c.ID, ref) {
			matches = append(matches, c.ID)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return "", fmt.Errorf("no container named %q", ref)
	}
	return "", fmt.Errorf("%q matches %d containers", ref, len(matches))
}
