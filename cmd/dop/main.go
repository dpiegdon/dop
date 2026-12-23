// Command dop is a top-like monitor for Docker containers, grouped by
// compose project.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/pflag"

	"github.com/dpiegdon/dop/internal/batch"
	"github.com/dpiegdon/dop/internal/collect"
	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/statsapi"
	"github.com/dpiegdon/dop/internal/table"
	"github.com/dpiegdon/dop/internal/ui"
)

// version is the release (semver); a build may override it with
// -ldflags "-X main.version=...".
var version = "0.7.0"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "dop:", table.Clean(err.Error()))
		os.Exit(1)
	}
}

const usageText = `Usage: dop [options]

  -H, --host ADDR         Docker daemon: unix://PATH or tcp://HOST:PORT
                          (default $DOCKER_HOST, then ` + docker.DefaultHost + `)
  -d, --delay DURATION    delay between updates, at least 100ms (default 1s)
  -s, --sort KEY          sort by name (default), cpu, mem, net, disk, psi or
                          pids
  -r, --reverse           reverse the sort order
  -o, --running           only running containers
  -f, --filter TEXT       only containers whose name, project or image
                          contains TEXT
  -F, --flat              no grouping by compose project
  -b, --batch             batch mode: plain text to stdout
  -n, --iterations N      batch: stop after N updates
  -j, --json              batch: one JSON document per update
  -c, --container NAME    batch: processes of one container, by name or ID
                          prefix
  -M, --no-mouse          no mouse support; also with $DOP_MOUSE set to off,
                          0, false or no
  -v, --version           print the version
  -h, --help              print this help

For development:
      --source S          metrics source: auto (default), cgroup or api
      --cgroup-root DIR   cgroup v2 mount point (default /sys/fs/cgroup)
      --proc-root DIR     proc mount point (default /proc)
`

// options are the parsed command line.
type options struct {
	host                 string
	interval             time.Duration
	batch, json          bool
	iterations           int
	procsOf              string
	sortBy               string
	reverse, flat        bool
	running              bool
	filter               string
	source               string
	cgroupRoot, procRoot string
	mouse                bool
	version, help        bool
}

// parseArgs parses the command line without the program name. Options
// needed only for development have no short form.
func parseArgs(args []string, mouse bool) (o options, err error) {
	fs := pflag.NewFlagSet("dop", pflag.ContinueOnError)
	fs.SortFlags = false
	fs.SetOutput(io.Discard)
	fs.StringVarP(&o.host, "host", "H", "", "")
	fs.DurationVarP(&o.interval, "delay", "d", time.Second, "")
	fs.StringVarP(&o.sortBy, "sort", "s", "name", "")
	fs.BoolVarP(&o.reverse, "reverse", "r", false, "")
	fs.BoolVarP(&o.running, "running", "o", false, "")
	fs.StringVarP(&o.filter, "filter", "f", "", "")
	fs.BoolVarP(&o.flat, "flat", "F", false, "")
	fs.BoolVarP(&o.batch, "batch", "b", false, "")
	fs.IntVarP(&o.iterations, "iterations", "n", 0, "")
	fs.BoolVarP(&o.json, "json", "j", false, "")
	fs.StringVarP(&o.procsOf, "container", "c", "", "")
	noMouse := fs.BoolP("no-mouse", "M", false, "")
	fs.BoolVarP(&o.version, "version", "v", false, "")
	fs.BoolVarP(&o.help, "help", "h", false, "")
	fs.StringVar(&o.source, "source", "auto", "")
	fs.StringVar(&o.cgroupRoot, "cgroup-root", "", "")
	fs.StringVar(&o.procRoot, "proc-root", "", "")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	o.mouse = mouse && !*noMouse
	switch {
	case o.help || o.version:
	case fs.NArg() > 0:
		err = fmt.Errorf("unexpected argument %q", fs.Arg(0))
	case o.interval < 100*time.Millisecond:
		err = errors.New("the delay must be at least 100ms")
	case (o.json || o.procsOf != "" || o.iterations != 0) && !o.batch:
		err = errors.New("-n, -j and -c need batch mode (-b)")
	case o.iterations < 0:
		err = errors.New("-n must not be negative")
	case o.json && o.procsOf != "":
		err = errors.New("-j and -c cannot be combined")
	}
	return o, err
}

func run() error {
	o, err := parseArgs(os.Args[1:], mouseDefault(os.Getenv("DOP_MOUSE")))
	if err != nil {
		return fmt.Errorf("%w (see dop --help)", err)
	}
	if o.help {
		fmt.Print(usageText)
		return nil
	}
	if o.version {
		fmt.Println("dop", version)
		return nil
	}
	key, ok := table.ParseSortKey(o.sortBy)
	if !ok {
		return fmt.Errorf("unknown sort key %q", o.sortBy)
	}
	opts := table.Options{Sort: key, Reverse: o.reverse, Flat: o.flat, RunningOnly: o.running, Filter: o.filter}

	client, err := docker.NewClient(o.host)
	if err != nil {
		return err
	}
	metrics, err := newSource(o.source, client, sample.Config{CgroupRoot: o.cgroupRoot, ProcRoot: o.procRoot})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store := docker.NewStore(client)
	// Only a daemon unreachable at startup is fatal; later outages are retried.
	if err := store.Sync(ctx); err != nil {
		return fmt.Errorf("cannot reach docker at %s: %w", client.Host(), err)
	}
	go store.Run(ctx)

	collector := collect.New(store, metrics)
	if o.batch {
		return runBatch(ctx, collector, store, o.interval, o.iterations, opts, o.json, o.procsOf)
	}

	deps := ui.Deps{
		Version:         version,
		SetFocus:        collector.SetFocus,
		SetThreads:      collector.SetThreads,
		Logs:            client.Logs,
		SetNetworkFocus: collector.SetNetworkFocus,
		InspectRaw: func(kind docker.Kind, id string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return client.InspectRaw(ctx, kind, id)
		},
		RefreshVolumeSizes: func() {
			// Expensive: the daemon walks the volumes' contents.
			if store.VolumeSizesAge() > time.Minute {
				store.RefreshVolumeSizes(ctx)
			}
		},
	}
	options := []tea.ProgramOption{tea.WithAltScreen(), tea.WithContext(ctx)}
	if o.mouse {
		options = append(options, tea.WithMouseCellMotion())
	}
	program := tea.NewProgram(ui.New(opts, deps), options...)
	go collector.Run(ctx, o.interval, func(s table.Snapshot) { program.Send(ui.SnapshotMsg(s)) })
	_, err = program.Run()
	if ctx.Err() != nil {
		return nil // interrupted by a signal
	}
	return err
}

// mouseDefault is whether the mouse is on given the value of $DOP_MOUSE.
func mouseDefault(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

// newSource returns the metrics source called name. The cgroup tree only
// exists on the machine the daemon runs on.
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

// forced is a stats API source that snapshots report as the fallback.
type forced struct{ *statsapi.Source }

func (forced) Fallen() bool { return true }

// runBatch prints snapshots as text or JSON. Rates need two readings, so
// output starts after one interval.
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
