// Package table turns a snapshot of containers and their metrics into the
// rows both the TUI and the batch output display: grouped by compose project,
// filtered and sorted.
package table

import (
	"fmt"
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

	// Processes of the focused container, when there is one.
	ProcsFor string // container ID
	Procs    []sample.Process
	ProcsOK  bool // false when the process list could not be read

	Networks []*docker.Network
	Volumes  []*docker.Volume
	Images   []*docker.Image
	// Log holds the most recent daemon events, oldest first.
	Log []docker.LogEntry
	// IfRates is the traffic of the host's network interfaces by name;
	// nil when it is not known.
	IfRates map[string]sample.IfRate
	// EndpointRates is the traffic of containers, by ID, on the network
	// EndpointRatesFor; containers whose traffic is not known are absent.
	EndpointRates    map[string]sample.IfRate
	EndpointRatesFor string
	// Fallback is set when metrics come from the Docker stats API
	// because the daemon's cgroup tree is not readable here.
	Fallback bool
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
	Key string
	// Group is the key of the group this row is, or for a container the
	// innermost group it belongs to: what folding at this row toggles.
	Group      string
	Name       string // display name without tree decoration
	Depth      int    // 0 for projects and flat rows, 1 and 2 below them
	Last       bool   // last among its siblings
	ParentLast bool   // depth 2 only: the parent is the last of its siblings

	Container *docker.Container // nil for group rows
	Metrics   sample.Metrics    // summed for group rows; limits are zero there

	// Group rows only.
	Running, Total int
	Collapsed      bool
	// Health is the worst health among the group's containers:
	// unhealthy, then starting, then healthy; "" when none has a health check.
	Health string
	// Members are the IDs of the group's visible containers.
	Members []string
}

// node is a row with the rows below it.
type node struct {
	row      Row
	children []*node
}

func (n *node) count(c *docker.Container) {
	n.row.Total++
	if c.Running() {
		n.row.Running++
	}
	n.row.Health = worseHealth(n.row.Health, c.Health)
}

func (n *node) include(e *Entry) {
	n.row.Members = append(n.row.Members, e.C.ID)
	add(&n.row.Metrics, e.M)
}

// ServiceKey returns the group key of a service with several replicas.
func ServiceKey(project, service string) string { return project + "\x00" + service }

// Build returns the rows to display for snap under opts.
func Build(snap Snapshot, opts Options) []Row {
	filter := strings.ToLower(opts.Filter)
	less := func(a, b *Row) bool {
		if c := compare(a, b, opts.Sort); c != 0 {
			return (c < 0) != opts.Reverse
		}
		return a.Name < b.Name
	}

	projects := map[string]*node{}
	services := map[string]*node{}
	var order []*node
	var flat []Row
	for i := range snap.Entries {
		e := &snap.Entries[i]
		c := e.C
		key := c.Project()
		if key == "" {
			key = StandaloneKey
		}
		p := projects[key]
		if p == nil {
			p = &node{row: Row{Kind: RowGroup, Key: "g:" + key, Group: key, Name: GroupName(key)}}
			projects[key] = p
			order = append(order, p)
		}
		// A service node is created for every compose service and
		// dissolved below unless it shows more than one container.
		var svc *node
		if c.Project() != "" && c.Service() != "" {
			skey := ServiceKey(c.Project(), c.Service())
			svc = services[skey]
			if svc == nil {
				svc = &node{row: Row{Kind: RowGroup, Key: "g:" + skey, Group: skey, Name: c.Service(), Depth: 1}}
				services[skey] = svc
				p.children = append(p.children, svc)
			}
		}
		// Group counts cover every container, visible or not.
		p.count(c)
		if svc != nil {
			svc.count(c)
		}
		if opts.RunningOnly && !c.Running() {
			continue
		}
		if filter != "" && !matches(c, filter) {
			continue
		}
		leaf := &node{row: Row{Kind: RowContainer, Key: "c:" + c.ID, Group: key, Name: c.Name, Container: c, Metrics: e.M}}
		if opts.Flat {
			flat = append(flat, leaf.row)
			continue
		}
		p.include(e)
		if svc == nil {
			leaf.row.Depth = 1
			p.children = append(p.children, leaf)
			continue
		}
		svc.include(e)
		svc.children = append(svc.children, leaf)
	}
	if opts.Flat {
		sort.SliceStable(flat, func(i, j int) bool { return less(&flat[i], &flat[j]) })
		return flat
	}

	sortNodes := func(nodes []*node) {
		sort.SliceStable(nodes, func(i, j int) bool { return less(&nodes[i].row, &nodes[j].row) })
		for i, n := range nodes {
			n.row.Last = i == len(nodes)-1
		}
	}
	// Containers of a service go by the service name, numbered when the
	// service has (or had) more than one.
	rename := func(svc, leaf *node) {
		c := leaf.row.Container
		leaf.row.Name = c.Service()
		if n := c.Labels[docker.LabelNumber]; n != "" && (svc.row.Total > 1 || n != "1") {
			leaf.row.Name += "-" + n
		}
	}
	var visible []*node
	for _, p := range order {
		children := p.children[:0]
		for _, n := range p.children {
			switch {
			case n.row.Kind == RowContainer:
				children = append(children, n)
			case len(n.children) == 1:
				// One visible container: show it in place of its service.
				leaf := n.children[0]
				rename(n, leaf)
				leaf.row.Depth = 1
				children = append(children, leaf)
			case len(n.children) > 1:
				n.row.Name = fmt.Sprintf("%s ×%d", n.row.Name, len(n.children))
				for _, leaf := range n.children {
					rename(n, leaf)
					leaf.row.Depth = 2
					leaf.row.Group = n.row.Group
				}
				children = append(children, n)
			}
		}
		p.children = children
		if len(children) > 0 {
			visible = append(visible, p)
		}
	}
	sort.SliceStable(visible, func(i, j int) bool {
		// Standalone containers are not a project; keep them at the end
		// wherever their sum would sort.
		if si, sj := visible[i].row.Group == StandaloneKey, visible[j].row.Group == StandaloneKey; si != sj {
			return sj
		}
		return less(&visible[i].row, &visible[j].row)
	})

	var rows []Row
	var emit func(n *node, parentLast bool)
	emit = func(n *node, parentLast bool) {
		n.row.ParentLast = parentLast
		if n.row.Kind == RowGroup {
			n.row.Collapsed = opts.Collapsed[n.row.Group]
		}
		rows = append(rows, n.row)
		if n.row.Collapsed {
			return
		}
		sortNodes(n.children)
		for _, c := range n.children {
			emit(c, n.row.Last)
		}
	}
	for _, p := range visible {
		emit(p, false)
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
