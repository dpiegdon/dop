package table

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"

	"github.com/dpiegdon/dop/internal/sample"
)

// ProcSort selects the column processes are ordered by.
type ProcSort int

// Process sort keys. ProcCPU is the default.
const (
	ProcCPU ProcSort = iota
	ProcMem
	ProcPID
	ProcRead
	ProcWrite
	ProcName
	numProcSorts
)

func (k ProcSort) String() string {
	return [...]string{"cpu", "mem", "pid", "read", "write", "name"}[k]
}

// Title returns the title of the column k sorts by, in mode.
func (k ProcSort) Title(mode Mode) string {
	switch {
	case mode != Rates && k == ProcCPU:
		return cpuTimeTitle
	case mode != Rates && k == ProcRead:
		return "READ"
	case mode != Rates && k == ProcWrite:
		return "WRITE"
	}
	return [...]string{"CPU%", "RSS", "PID", "READ/s", "WRITE/s", "COMMAND"}[k]
}

// procSortOrder is the order the UI cycles through the keys: that of their
// columns.
var procSortOrder = [numProcSorts]ProcSort{ProcPID, ProcCPU, ProcMem, ProcRead, ProcWrite, ProcName}

// Next returns the key after k in column order, wrapping around.
func (k ProcSort) Next() ProcSort { return k.step(1) }

// Prev returns the key before k in column order, wrapping around.
func (k ProcSort) Prev() ProcSort { return k.step(len(procSortOrder) - 1) }

func (k ProcSort) step(n int) ProcSort {
	i := slices.Index(procSortOrder[:], k)
	return procSortOrder[(i+n)%len(procSortOrder)]
}

// ProcOptions control how process rows are built.
type ProcOptions struct {
	Sort ProcSort
	// Reverse flips the natural order, which is ascending for PIDs and
	// names and descending for usage.
	Reverse bool
	Tree    bool // place processes below their parents
	Threads bool // list the threads of a process below it
	// Filter is a case-insensitive substring of the command, or a PID. In
	// a tree, the ancestors of matching processes are shown as well.
	Filter string
	// Totals selects rates or totals for CPU and I/O, shown and sorted by.
	Totals Totals
}

// ProcRow is one line of the process table.
type ProcRow struct {
	P      *sample.Process
	Key    string // identifies the row across snapshots: "p:<pid>", "t:<tid>"
	Prefix string // tree drawing in front of the command
	// Mode is what the CPU and I/O cells show; Amounts are their values
	// in a totals mode.
	Mode    Mode
	Amounts Amounts
}

// BuildProcs returns the rows to display for procs under opts. The rows
// point into procs.
func BuildProcs(procs []sample.Process, opts ProcOptions) []ProcRow {
	amounts := make(map[*sample.Process]Amounts, len(procs))
	compare := func(a, b *sample.Process) int {
		c := compareProcs(a, b, opts.Sort, opts.Totals.Mode, amounts)
		if opts.Reverse {
			c = -c
		}
		return cmp.Or(c, cmp.Compare(a.Pid, b.Pid))
	}
	order := func(procs []sample.Process) []*sample.Process {
		sorted := make([]*sample.Process, len(procs))
		for i := range procs {
			sorted[i] = &procs[i]
			if opts.Totals.Mode != Rates {
				amounts[sorted[i]] = opts.Totals.Process(sorted[i])
			}
		}
		slices.SortStableFunc(sorted, compare)
		return sorted
	}
	sorted := order(procs)
	// tasks are the threads to show below each process: all if the process
	// matches the filter, else the matching ones.
	tasks := map[*sample.Process][]*sample.Process{}
	if opts.Threads {
		for _, p := range sorted {
			all := matchesProc(p, opts.Filter)
			for _, t := range order(p.Tasks) {
				if all || matchesProc(t, opts.Filter) {
					tasks[p] = append(tasks[p], t)
				}
			}
		}
	}
	shown := func(p *sample.Process) bool { return len(tasks[p]) > 0 || matchesProc(p, opts.Filter) }

	parent := map[*sample.Process]*sample.Process{}
	if opts.Tree {
		parent = procParents(sorted)
	}
	rows := procRows(sorted, parent, tasks, shown)
	for i := range rows {
		rows[i].Mode = opts.Totals.Mode
		rows[i].Amounts = amounts[rows[i].P]
	}
	return rows
}

// procParents returns the parent of each of the processes that has one
// among them.
func procParents(sorted []*sample.Process) map[*sample.Process]*sample.Process {
	byPid := make(map[int]*sample.Process, len(sorted))
	for _, p := range sorted {
		byPid[p.Pid] = p
	}
	parent := make(map[*sample.Process]*sample.Process, len(sorted))
	for _, p := range sorted {
		if pp := byPid[p.PPid]; pp != nil {
			parent[p] = pp
		}
	}
	// /proc is not read atomically, so with PID reuse parents can appear to
	// form a cycle. Cut each one at its first member, or its members would
	// have no root.
	const unseen, walking, rooted = 0, 1, 2
	state := make(map[*sample.Process]int, len(sorted))
	order := make(map[*sample.Process]int, len(sorted))
	for i, p := range sorted {
		order[p] = i
	}
	for _, p := range sorted {
		var path []*sample.Process
		a := p
		for ; a != nil && state[a] == unseen; a = parent[a] {
			state[a] = walking
			path = append(path, a)
		}
		if a != nil && state[a] == walking { // a is on its own path
			first := a
			for q := parent[a]; q != a; q = parent[q] {
				if order[q] < order[first] {
					first = q
				}
			}
			delete(parent, first)
		}
		for _, q := range path {
			state[q] = rooted
		}
	}
	return parent
}

// procRows arranges the shown processes below their parents and the ancestors
// of those, keeping the given order among siblings, with their tasks first
// below each.
func procRows(sorted []*sample.Process, parent map[*sample.Process]*sample.Process,
	tasks map[*sample.Process][]*sample.Process, shown func(*sample.Process) bool) []ProcRow {
	keep := make(map[*sample.Process]bool, len(sorted))
	for _, p := range sorted {
		if shown(p) {
			for a := p; a != nil && !keep[a]; a = parent[a] {
				keep[a] = true
			}
		}
	}
	// Roots are the children of nil.
	children := map[*sample.Process][]*sample.Process{}
	for _, p := range sorted {
		if keep[p] {
			children[parent[p]] = append(children[parent[p]], p)
		}
	}

	var rows []ProcRow
	var below func(p *sample.Process, indent string, depth int)
	below = func(p *sample.Process, indent string, depth int) {
		items := append(slices.Clone(tasks[p]), children[p]...)
		for i, c := range items {
			branch, next := "├ ", "│ "
			if i == len(items)-1 {
				branch, next = "└ ", "  "
			}
			if depth >= maxTreeDepth { // deeper levels are drawn at this one
				branch, next = "", ""
			}
			rows = append(rows, procRow(c, indent+branch))
			if !c.Thread {
				below(c, indent+next, depth+1)
			}
		}
	}
	for _, p := range children[nil] {
		rows = append(rows, procRow(p, ""))
		below(p, "", 1)
	}
	return rows
}

// maxTreeDepth is the deepest level of the process tree that is indented.
const maxTreeDepth = 32

func procRow(p *sample.Process, prefix string) ProcRow {
	kind := "p"
	if p.Thread {
		kind = "t"
	}
	return ProcRow{P: p, Key: fmt.Sprintf("%s:%d", kind, p.Pid), Prefix: prefix}
}

// procCommand returns the command line, or the short name of a process that
// has none. It is not safe to print.
func procCommand(p *sample.Process) string {
	return cmp.Or(p.Cmdline, p.Comm)
}

func matchesProc(p *sample.Process, filter string) bool {
	return contains(filter, procCommand(p)) || strconv.Itoa(p.Pid) == filter
}

// compareProcs orders a before b (negative) in the natural direction of key,
// by the values shown in mode.
func compareProcs(a, b *sample.Process, key ProcSort, mode Mode, amounts map[*sample.Process]Amounts) int {
	if mode != Rates {
		x, y := amounts[a], amounts[b]
		switch key {
		case ProcCPU:
			return cmp.Compare(y.CPU, x.CPU)
		case ProcRead:
			return cmp.Compare(y.DiskRead, x.DiskRead)
		case ProcWrite:
			return cmp.Compare(y.DiskWrite, x.DiskWrite)
		}
	}
	switch key {
	case ProcCPU:
		return cmp.Compare(b.CPUPercent, a.CPUPercent)
	case ProcMem:
		return cmp.Compare(b.RSS, a.RSS)
	case ProcPID:
		return cmp.Compare(a.Pid, b.Pid)
	case ProcRead:
		return cmp.Compare(b.ReadRate, a.ReadRate)
	case ProcWrite:
		return cmp.Compare(b.WriteRate, a.WriteRate)
	case ProcName:
		return cmp.Compare(procCommand(a), procCommand(b))
	}
	return 0
}

// ProcCols returns the columns of the process table in Rates.
func ProcCols() []Col { return ProcColsFor(Rates) }

// ProcColsFor returns the columns of the process table in mode.
func ProcColsFor(mode Mode) []Col {
	cpu, read, write := "CPU%", "READ/s", "WRITE/s"
	if mode != Rates {
		cpu, read, write = cpuTimeTitle, "READ", "WRITE"
	}
	return []Col{
		{Title: "PID", Width: 7, Right: true},
		{Title: "NSPID", Width: 6, Right: true, Prio: 4},
		{Title: "USER", Width: 8, Prio: 3},
		{Title: "S", Width: 1},
		{Title: cpu, Width: 6, Right: true},
		{Title: "RSS", Width: 6, Right: true},
		{Title: "THR", Width: 4, Right: true, Prio: 5},
		{Title: read, Width: 7, Right: true, Prio: 6},
		{Title: write, Width: 8, Right: true, Prio: 6},
		{Title: "COMMAND", Width: 18, Flex: true},
	}
}

// Grid returns the cells of a process row for ProcCols.
func (r *ProcRow) Grid() []Cell {
	p := r.P
	var nspid, cpu, read, write string
	if p.NSPid != 0 {
		nspid = strconv.Itoa(p.NSPid)
	}
	user := Clean(p.User)
	if user == "" && p.UID != -1 {
		user = strconv.Itoa(p.UID)
		if p.UserDenied {
			user += Unknown
		}
	}
	if p.IODenied {
		read, write = Unknown, Unknown
	}
	switch a := &r.Amounts; {
	case r.Mode != Rates:
		if a.CPUOK {
			cpu = CPUTime(a.CPU)
		}
		if a.IOOK {
			read, write = Bytes(float64(a.DiskRead)), Bytes(float64(a.DiskWrite))
		}
	case p.HasRates:
		cpu = fmt.Sprintf("%.0f%%", p.CPUPercent)
		if p.IOOK {
			read, write = Bytes(p.ReadRate), Bytes(p.WriteRate)
		}
	}
	command := Span{Text: Clean(p.Cmdline)}
	rss, threads := Bytes(float64(p.RSS)), strconv.Itoa(p.Threads)
	switch {
	case p.Thread: // shares its memory with the process
		command = Span{"{" + Clean(p.Comm) + "}", Dim}
		rss, threads = "", ""
	case p.Cmdline == "":
		command = Span{"[" + Clean(p.Comm) + "]", Dim}
	}
	cell := Cell{command}
	// Line styles an overlong cell like its first span, so there must not
	// be an empty one.
	if r.Prefix != "" {
		cell = Cell{{Text: r.Prefix}, command}
	}
	return []Cell{
		Text(strconv.Itoa(p.Pid)),
		Text(nspid),
		Text(user),
		Styled(Clean(string(rune(p.State))), procStateStyle(p.State)),
		Text(cpu),
		Text(rss),
		Text(threads),
		unknownDim(read),
		unknownDim(write),
		cell,
	}
}

func procStateStyle(state byte) Style {
	switch state {
	case 'R':
		return Good
	case 'Z':
		return Bad
	case 'D', 'T', 't':
		return Warn
	}
	return Plain
}
