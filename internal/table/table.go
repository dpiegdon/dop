// Package table turns a snapshot of containers and their metrics into the
// rows both the TUI and the batch output display: grouped by compose project,
// filtered and sorted.
package table

import (
	"sort"
	"strings"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
)

// Entry is one container with its latest metrics.
type Entry struct {
	C *docker.Container
	M sample.Metrics
}

// Snapshot is everything shown at one point in time.
type Snapshot struct {
	Time    time.Time
	Host    sample.Host
	Entries []Entry
	Err     error // current daemon connection problem, if any
}

// SortKey selects the column rows are ordered by.
type SortKey int

// Sort keys, in the order the UI cycles through them.
const (
	SortName SortKey = iota
	SortCPU
	SortMem
	SortNet
	SortDisk
	SortPids
	numSortKeys
)

func (k SortKey) String() string {
	return [...]string{"name", "cpu", "mem", "net", "disk", "pids"}[k]
}

// Next returns the key after k, wrapping around; Prev the one before.
func (k SortKey) Next() SortKey { return (k + 1) % numSortKeys }

// Prev returns the key before k, wrapping around.
func (k SortKey) Prev() SortKey { return (k + numSortKeys - 1) % numSortKeys }

// ParseSortKey returns the key named s.
func ParseSortKey(s string) (SortKey, bool) {
	for k := SortName; k < numSortKeys; k++ {
		if k.String() == s {
			return k, true
		}
	}
	return 0, false
}

// Options control how rows are built.
type Options struct {
	Sort SortKey
	// Reverse flips the natural order, which is ascending for names and
	// descending for usage.
	Reverse     bool
	Flat        bool            // no project rows
	RunningOnly bool            // hide containers that are not running
	Filter      string          // case-insensitive substring of name, project or image
	Collapsed   map[string]bool // group keys whose containers are hidden
}

// RowKind distinguishes project rows from container rows.
type RowKind int

// Row kinds.
const (
	RowGroup RowKind = iota
	RowContainer
)

// StandaloneKey is the group key of containers without a compose project.
const StandaloneKey = "\x00standalone"

// Row is one line of the table.
type Row struct {
	Kind RowKind
	// Key identifies the row across snapshots: "g:<group key>" or
	// "c:<container ID>".
	Key   string
	Group string // group key this row is or belongs to
	Name  string // display name without tree decoration
	Depth int    // 0 for groups and flat rows, 1 for containers in a group
	Last  bool   // last container of its group

	Container *docker.Container // nil for group rows
	Metrics   sample.Metrics    // summed for group rows; limits are zero there

	// Group rows only.
	Running, Total int
	Collapsed      bool
	// Health is the worst health among the group's containers:
	// unhealthy, then starting, then healthy; "" when none has a health check.
	Health string
}

// Build returns the rows to display for snap under opts.
func Build(snap Snapshot, opts Options) []Row {
	filter := strings.ToLower(opts.Filter)
	type group struct {
		key     string
		row     Row
		members []Row
	}
	groups := map[string]*group{}
	var order []*group

	services := map[[2]string]int{}
	for _, e := range snap.Entries {
		services[[2]string{e.C.Project(), e.C.Service()}]++
	}

	for i := range snap.Entries {
		e := &snap.Entries[i]
		key := e.C.Project()
		if key == "" {
			key = StandaloneKey
		}
		g := groups[key]
		if g == nil {
			g = &group{key: key, row: Row{Kind: RowGroup, Key: "g:" + key, Group: key, Name: GroupName(key)}}
			groups[key] = g
			order = append(order, g)
		}
		// Group counts cover every container of the project, visible or not.
		g.row.Total++
		if e.C.Running() {
			g.row.Running++
		}
		g.row.Health = worseHealth(g.row.Health, e.C.Health)
		if opts.RunningOnly && !e.C.Running() {
			continue
		}
		if filter != "" && !matches(e.C, filter) {
			continue
		}
		name := e.C.Name
		if !opts.Flat && e.C.Project() != "" && e.C.Service() != "" {
			name = e.C.Service()
			if n := e.C.Labels[docker.LabelNumber]; services[[2]string{e.C.Project(), e.C.Service()}] > 1 || (n != "" && n != "1") {
				name += "-" + n
			}
		}
		g.members = append(g.members, Row{
			Kind: RowContainer, Key: "c:" + e.C.ID, Group: key, Name: name,
			Container: e.C, Metrics: e.M,
		})
		add(&g.row.Metrics, e.M)
	}

	less := func(a, b *Row) bool {
		if c := compare(a, b, opts.Sort); c != 0 {
			return (c < 0) != opts.Reverse
		}
		return a.Name < b.Name
	}

	var rows []Row
	if opts.Flat {
		for _, g := range order {
			rows = append(rows, g.members...)
		}
		sort.SliceStable(rows, func(i, j int) bool { return less(&rows[i], &rows[j]) })
		return rows
	}

	visible := order[:0]
	for _, g := range order {
		if len(g.members) > 0 {
			visible = append(visible, g)
		}
	}
	sort.SliceStable(visible, func(i, j int) bool {
		// Standalone containers are not a project; keep them at the end
		// wherever their sum would sort.
		if si, sj := visible[i].key == StandaloneKey, visible[j].key == StandaloneKey; si != sj {
			return sj
		}
		return less(&visible[i].row, &visible[j].row)
	})
	for _, g := range visible {
		g.row.Collapsed = opts.Collapsed[g.key]
		rows = append(rows, g.row)
		if g.row.Collapsed {
			continue
		}
		sort.SliceStable(g.members, func(i, j int) bool { return less(&g.members[i], &g.members[j]) })
		for i := range g.members {
			g.members[i].Depth = 1
			g.members[i].Last = i == len(g.members)-1
		}
		rows = append(rows, g.members...)
	}
	return rows
}

// GroupName returns the display name of a group key.
func GroupName(key string) string {
	if key == StandaloneKey {
		return "(standalone)"
	}
	return key
}

func matches(c *docker.Container, filter string) bool {
	return strings.Contains(strings.ToLower(c.Name), filter) ||
		strings.Contains(strings.ToLower(c.Project()), filter) ||
		strings.Contains(strings.ToLower(c.Image), filter)
}

// add accumulates usage (not limits) of m into sum.
func add(sum *sample.Metrics, m sample.Metrics) {
	if !m.OK {
		return
	}
	sum.OK = true
	sum.HasRates = sum.HasRates || m.HasRates
	sum.CPUPercent += m.CPUPercent
	sum.Throttled += m.Throttled
	sum.MemUsage += m.MemUsage
	sum.OOMKills += m.OOMKills
	sum.Pids += m.Pids
	sum.DiskRead += m.DiskRead
	sum.DiskWrite += m.DiskWrite
	if m.NetOK {
		sum.NetOK = true
		sum.NetRx += m.NetRx
		sum.NetTx += m.NetTx
	}
}

// compare orders a before b (negative) in the natural direction of key.
func compare(a, b *Row, key SortKey) int {
	var x, y float64
	switch key {
	case SortName:
		return strings.Compare(a.Name, b.Name)
	case SortCPU:
		x, y = a.Metrics.CPUPercent, b.Metrics.CPUPercent
	case SortMem:
		x, y = float64(a.Metrics.MemUsage), float64(b.Metrics.MemUsage)
	case SortNet:
		x, y = a.Metrics.NetRx+a.Metrics.NetTx, b.Metrics.NetRx+b.Metrics.NetTx
	case SortDisk:
		x, y = a.Metrics.DiskRead+a.Metrics.DiskWrite, b.Metrics.DiskRead+b.Metrics.DiskWrite
	case SortPids:
		x, y = float64(a.Metrics.Pids), float64(b.Metrics.Pids)
	}
	switch {
	case x > y:
		return -1
	case x < y:
		return 1
	}
	return 0
}

var healthRank = map[string]int{"": 0, "healthy": 1, "starting": 2, "unhealthy": 3}

func worseHealth(a, b string) string {
	if healthRank[b] > healthRank[a] {
		return b
	}
	return a
}
