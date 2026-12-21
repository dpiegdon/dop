// Command dop is a top-like monitor for Docker containers, grouped by
// compose project.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/batch"
	"github.com/dpiegdon/dop/internal/collect"
	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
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
		host       = flag.String("host", "", "Docker daemon socket (default $DOCKER_HOST or "+docker.DefaultHost+")")
		interval   = flag.Duration("d", time.Second, "delay between updates")
		batchMode  = flag.Bool("b", false, "batch mode: print plain text instead of the interactive UI")
		iterations = flag.Int("n", 0, "batch mode: stop after this many updates (0 = run until interrupted)")
		sortBy     = flag.String("s", "name", "sort by: name, cpu, mem, net, disk, pids")
		reverse    = flag.Bool("r", false, "reverse the sort order")
		flat       = flag.Bool("flat", false, "do not group containers by compose project")
		running    = flag.Bool("o", false, "show only running containers")
		filter     = flag.String("f", "", "show only containers whose name, project or image contains this text")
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
	key, ok := table.ParseSortKey(*sortBy)
	if !ok {
		return fmt.Errorf("unknown sort key %q", *sortBy)
	}
	opts := table.Options{Sort: key, Reverse: *reverse, Flat: *flat, RunningOnly: *running, Filter: *filter}

	client, err := docker.NewClient(*host)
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

	collector := &collect.Collector{
		Store:   store,
		Sampler: sample.New(sample.Config{CgroupRoot: *cgroupRoot, ProcRoot: *procRoot}),
	}

	if *batchMode {
		return runBatch(ctx, collector, *interval, *iterations, opts)
	}

	program := tea.NewProgram(ui.New(opts), tea.WithAltScreen(), tea.WithContext(ctx))
	go collector.Run(ctx, *interval, func(s table.Snapshot) { program.Send(ui.SnapshotMsg(s)) })
	_, err = program.Run()
	if ctx.Err() != nil {
		return nil // interrupted by a signal: a normal way to leave
	}
	return err
}

// runBatch prints snapshots as text. Rates need two readings, so the first
// reading is taken silently and output starts one interval later.
func runBatch(ctx context.Context, c *collect.Collector, interval time.Duration, iterations int, opts table.Options) error {
	c.Snapshot(time.Now())
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for n := 0; iterations == 0 || n < iterations; n++ {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		if err := batch.Write(os.Stdout, c.Snapshot(time.Now()), opts); err != nil {
			return err
		}
	}
	return nil
}
