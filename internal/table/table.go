// Package table turns a snapshot into the rows, columns and cells the TUI and
// the batch output display. It has no terminal code.
package table

import (
	"cmp"
	"fmt"
	"slices"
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
	SortPSI
	SortPids
	numSortKeys
)

func (k SortKey) String() string {
	return [...]string{"name", "cpu", "mem", "net", "disk", "psi", "pids"}[k]
}

// Title returns the title of the column k sorts by, in mode.
func (k SortKey) Title(mode Mode) string {
	if k == SortCPU && mode != Rates {
		return cpuTimeTitle
	}
	return [...]string{"NAME", "CPU%", "MEM", "NET rx/tx", "DISK r/w", "PSI", "PIDS"}[k]
}

// Next returns the key after k, wrapping around.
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
	Flat        bool            // no group rows
	RunningOnly bool            // hide containers that are not running
	Filter      string          // case-insensitive substring of name, project or image
	Collapsed   map[string]bool // group keys whose containers are hidden
	// Totals selects rates or totals for CPU, NET and DISK, shown and
	// sorted by.
	Totals Totals
}

// RowKind distinguishes group rows from container rows.
type RowKind int

// Row kinds.
const (
	RowGroup RowKind = iota
	RowContainer
)

// StandaloneKey is the group key of containers without a compose project.
const StandaloneKey = "\x00standalone"

// Row is one line of the container table.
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
	// Metrics are summed for group rows; limits, Memory and PSI are zero
	// there.
	Metrics sample.Metrics
	// Pressure is the highest 10 s average of the three PSI resources in
	// percent, 0 if unknown; for group rows the maximum of their members.
	Pressure float64
	// PressureOK says that pressure is known, for group rows of any member.
	PressureOK bool
	// Mode is what the CPU, NET and DISK cells show; Amounts are their
	// values in a totals mode, summed for group rows.
	Mode    Mode
	Amounts Amounts

	// Group rows only.
	Running, Total int
	Collapsed      bool
	// Health is the worst health among the group's containers:
	// unhealthy, then starting, then healthy; "" when none has a health check.
	Health string
	// Published is the number of host ports reachable from other hosts;
	// summed for group rows.
	Published int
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

func (n *node) include(e *Entry, a Amounts) {
	n.row.Members = append(n.row.Members, e.C.ID)
	n.row.Published += e.C.Published()
	add(&n.row.Metrics, e.M)
	n.row.Pressure = max(n.row.Pressure, e.M.PSI.Highest())
	n.row.PressureOK = n.row.PressureOK || e.M.PSI.Known()
	n.row.Amounts.add(a)
}

// ServiceKey returns the group key of a service with several replicas.
func ServiceKey(project, service string) string { return project + "\x00" + service }

// Build returns the rows to display for snap under opts.
func Build(snap Snapshot, opts Options) []Row {
	mode := opts.Totals.Mode
	order := func(a, b *Row) int {
		c := compareRows(a, b, opts.Sort, mode)
		if opts.Reverse {
			c = -c
		}
		return cmp.Or(c, cmp.Compare(a.Name, b.Name))
	}

	projects := map[string]*node{}
	services := map[string]*node{}
	var groups []*node // projects in order of appearance
	var flat []Row
	for i := range snap.Entries {
		e := &snap.Entries[i]
		c := e.C
		key := cmp.Or(c.Project(), StandaloneKey)
		p := projects[key]
		if p == nil {
			p = &node{row: Row{Kind: RowGroup, Key: "g:" + key, Group: key, Name: GroupName(key), Mode: mode}}
			projects[key] = p
			groups = append(groups, p)
		}
		// A service node is created for every compose service and
		// dissolved below unless it shows more than one container.
		var svc *node
		if c.Project() != "" && c.Service() != "" {
			skey := ServiceKey(c.Project(), c.Service())
			svc = services[skey]
			if svc == nil {
				svc = &node{row: Row{Kind: RowGroup, Key: "g:" + skey, Group: skey, Name: c.Service(), Depth: 1, Mode: mode}}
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
		if !contains(opts.Filter, c.Name, c.Project(), c.Image) {
			continue
		}
		var amounts Amounts
		if mode != Rates {
			amounts = opts.Totals.Container(c.ID, &e.M)
		}
		leaf := &node{row: Row{
			Kind: RowContainer, Key: "c:" + c.ID, Group: key, Name: c.Name, Container: c, Metrics: e.M,
			Pressure: e.M.PSI.Highest(), PressureOK: e.M.PSI.Known(), Published: c.Published(), Mode: mode, Amounts: amounts,
		}}
		if opts.Flat {
			flat = append(flat, leaf.row)
			continue
		}
		p.include(e, amounts)
		if svc == nil {
			leaf.row.Depth = 1
			p.children = append(p.children, leaf)
			continue
		}
		svc.include(e, amounts)
		svc.children = append(svc.children, leaf)
	}
	if opts.Flat {
		slices.SortStableFunc(flat, func(a, b Row) int { return order(&a, &b) })
		return flat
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
	for _, p := range groups {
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
	slices.SortStableFunc(visible, func(a, b *node) int {
		// Standalone containers go last under every sort key.
		if a.row.Group == StandaloneKey {
			return 1
		}
		if b.row.Group == StandaloneKey {
			return -1
		}
		return order(&a.row, &b.row)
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
		slices.SortStableFunc(n.children, func(a, b *node) int { return order(&a.row, &b.row) })
		for i, c := range n.children {
			c.row.Last = i == len(n.children)-1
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
	sum.NetDenied = sum.NetDenied || m.NetDenied
	if m.NetOK {
		sum.NetOK = true
		sum.NetRx += m.NetRx
		sum.NetTx += m.NetTx
	}
}

// compareRows orders a before b (negative) in the natural direction of key,
// by the values shown in mode.
func compareRows(a, b *Row, key SortKey, mode Mode) int {
	x, y := &a.Metrics, &b.Metrics
	if mode != Rates {
		p, q := &a.Amounts, &b.Amounts
		switch key {
		case SortCPU:
			return cmp.Compare(q.CPU, p.CPU)
		case SortNet:
			return cmp.Compare(q.NetRx+q.NetTx, p.NetRx+p.NetTx)
		case SortDisk:
			return cmp.Compare(q.DiskRead+q.DiskWrite, p.DiskRead+p.DiskWrite)
		}
	}
	switch key {
	case SortName:
		return cmp.Compare(a.Name, b.Name)
	case SortCPU:
		return cmp.Compare(y.CPUPercent, x.CPUPercent)
	case SortMem:
		return cmp.Compare(y.MemUsage, x.MemUsage)
	case SortNet:
		return cmp.Compare(y.NetRx+y.NetTx, x.NetRx+x.NetTx)
	case SortDisk:
		return cmp.Compare(y.DiskRead+y.DiskWrite, x.DiskRead+x.DiskWrite)
	case SortPSI:
		return cmp.Compare(b.Pressure, a.Pressure)
	case SortPids:
		return cmp.Compare(y.Pids, x.Pids)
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

// Denied reports whether a value in the snapshot could not be read for lack
// of permission.
func (s *Snapshot) Denied() bool {
	for _, e := range s.Entries {
		if e.M.NetDenied {
			return true
		}
	}
	for _, p := range s.Procs {
		if p.IODenied || p.UserDenied {
			return true
		}
	}
	for _, r := range s.EndpointRates {
		if r.Denied {
			return true
		}
	}
	return false
}
