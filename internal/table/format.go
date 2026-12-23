package table

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
)

// Cells holds the formatted text of one row, column by column.
type Cells struct {
	Name, State      string
	Health           string // "", healthy, unhealthy or starting
	CPU, CPULimit    string
	Mem, MemLimit    string
	Net, Disk, Pids  string
	PSI              string // highest pressure, "" if unknown
	PSIStyle         Style
	Published        string  // reachable host ports, "" for none
	CPUFrac, MemFrac float64 // usage as a fraction of the limit, -1 without one
	Throttled, OOM   bool
	Dim              bool // not running: nothing to measure
	Group            bool // project or service row
}

// Unknown stands for a value that could not be read for lack of permission.
const Unknown = "?"

// unknownDim returns the cell of s, dimmed if s is Unknown.
func unknownDim(s string) Cell {
	if s == Unknown {
		return Styled(s, Dim)
	}
	return Text(s)
}

// Format returns the text of row at time now.
func Format(r *Row, now time.Time) Cells {
	m := &r.Metrics
	c := Cells{Name: treeName(r), CPUFrac: -1, MemFrac: -1}
	if r.Kind == RowGroup {
		c.Group = true
		c.State = fmt.Sprintf("%d/%d up", r.Running, r.Total)
		c.Health = r.Health
	} else {
		c.Health = Clean(r.Container.Health)
		c.State = Clean(containerState(r.Container, now))
		c.Dim = !r.Container.Running()
	}
	if r.Published > 0 {
		c.Published = strconv.Itoa(r.Published)
	}
	if !m.OK {
		return c
	}
	switch a := &r.Amounts; {
	case r.Mode != Rates:
		c.CPU = CPUTime(a.CPU)
		c.Disk = Bytes(float64(a.DiskRead)) + "/" + Bytes(float64(a.DiskWrite))
		if m.NetOK {
			c.Net = Bytes(float64(a.NetRx)) + "/" + Bytes(float64(a.NetTx))
		}
	case m.HasRates:
		c.CPU = fmt.Sprintf("%.0f%%", m.CPUPercent)
		c.Disk = Bytes(m.DiskRead) + "/" + Bytes(m.DiskWrite)
		if m.NetOK {
			c.Net = Bytes(m.NetRx) + "/" + Bytes(m.NetTx)
		}
	}
	switch {
	case r.Kind == RowContainer && r.Container.NetworkMode == "host":
		c.Net = "host"
	case m.NetDenied && c.Net == "":
		c.Net = Unknown
	case m.NetDenied:
		c.Net = "≥" + c.Net // some members could not be read
	}
	c.Mem = Bytes(float64(m.MemUsage))
	c.Pids = pidsText(r)
	if p := math.Round(r.Pressure); p > 0 {
		c.PSI, c.PSIStyle = fmt.Sprintf("%.0f%%", p), PressureStyle(p)
	} else if r.PressureOK {
		c.PSI, c.PSIStyle = "0%", Dim
	}
	c.Throttled = m.Throttled > 0
	c.OOM = m.OOMKills > 0
	if r.Kind == RowGroup {
		return c
	}
	if m.CPULimit > 0 {
		c.CPULimit = trimFloat(m.CPULimit)
		if m.HasRates {
			c.CPUFrac = m.CPUPercent / 100 / m.CPULimit
		}
	}
	if m.MemLimit > 0 {
		c.MemLimit = Bytes(float64(m.MemLimit))
		c.MemFrac = float64(m.MemUsage) / float64(m.MemLimit)
	}
	return c
}

func treeName(r *Row) string {
	name := Clean(r.Name)
	if r.Kind == RowGroup {
		name = foldMarker(r.Collapsed) + name
	}
	if r.Depth == 0 {
		return name
	}
	branch := "├ "
	if r.Last {
		branch = "└ "
	}
	if r.Depth == 1 {
		return "  " + branch + name
	}
	if r.ParentLast {
		return "      " + branch + name
	}
	return "  │   " + branch + name
}

// foldMarker returns the marker in front of a group's name.
func foldMarker(collapsed bool) string {
	if collapsed {
		return "▶ "
	}
	return "▼ "
}

// containerState describes c's lifecycle state in a few characters.
func containerState(c *docker.Container, now time.Time) string {
	s := c.State
	switch s {
	case "running":
		s = "up " + Duration(now.Sub(c.StartedAt))
	case "exited":
		s = fmt.Sprintf("exited (%d)", c.ExitCode)
	}
	if c.RestartCount > 0 {
		s += fmt.Sprintf(" ↻%d", c.RestartCount)
	}
	return s
}

// Duration formats d with a single unit, like "42s", "17m", "5h" or "12d".
func Duration(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// Bytes formats a byte count or byte rate in at most four characters, with
// a binary unit suffix from 1000 up, like "0", "980", "1.2K", "410M" or "1.5G".
func Bytes(v float64) string {
	if v < 1000 {
		return fmt.Sprintf("%.0f", v)
	}
	for _, unit := range "KMGTPE" {
		v /= 1024
		if v < 9.95 {
			return fmt.Sprintf("%.1f%c", v, unit)
		}
		if v < 999.5 {
			return fmt.Sprintf("%.0f%c", v, unit)
		}
	}
	return "huge"
}

// PressureStyle returns the style of a PSI average in percent.
func PressureStyle(percent float64) Style {
	switch {
	case percent >= 40:
		return Bad
	case percent >= 10:
		return Warn
	}
	return Plain
}

func trimFloat(f float64) string {
	s := strings.TrimRight(fmt.Sprintf("%.2f", f), "0")
	return strings.TrimSuffix(s, ".")
}

// limitText renders usage against a limit as plain text, like "31% of 2"
// with an optional one-character flag appended.
func limitText(frac float64, limit, flag string) string {
	var s string
	switch {
	case limit == "":
	case frac < 0:
		s = "of " + limit
	default:
		s = fmt.Sprintf("%.0f%% of %s", frac*100, limit)
	}
	if flag != "" {
		s = strings.TrimSpace(s + " " + flag)
	}
	return s
}

// flags returns the one-character markers for the CPU and memory limit
// cells: "T" when CPU was throttled, "!" when the container has had OOM
// kills.
func (c *Cells) flags() (cpu, mem string) {
	if c.Throttled {
		cpu = "T"
	}
	if c.OOM {
		mem = "!"
	}
	return cpu, mem
}

// SparkWidth is the number of samples in a CPU history sparkline.
const SparkWidth = 8

// cpuTimeTitle is the title of the CPU column in the totals modes.
const cpuTimeTitle = "TIME"

// pidsText is the PIDS cell of a row with known metrics: the tasks, with
// the limit for a container that has one.
func pidsText(r *Row) string {
	if m := &r.Metrics; r.Kind != RowGroup && m.PidsLimit > 0 {
		return fmt.Sprintf("%d/%d", m.Pids, m.PidsLimit)
	}
	return fmt.Sprint(r.Metrics.Pids)
}

// ContainerColsOf returns the columns of the container table in mode, with
// PIDS wide enough for rows.
func ContainerColsOf(mode Mode, rows []Row) []Col {
	cols := ContainerColsFor(mode)
	for i := range cols {
		if cols[i].Title != "PIDS" {
			continue
		}
		for j := range rows {
			if rows[j].Metrics.OK {
				cols[i].Width = max(cols[i].Width, len(pidsText(&rows[j])))
			}
		}
	}
	return cols
}

// ContainerCols returns the columns of the container table in Rates.
func ContainerCols() []Col { return ContainerColsFor(Rates) }

// ContainerColsFor returns the columns of the container table in mode.
func ContainerColsFor(mode Mode) []Col {
	cpu := "CPU%"
	if mode != Rates {
		cpu = cpuTimeTitle
	}
	return []Col{
		{Title: "NAME", Width: 14, Flex: true},
		{Title: "STATE", Width: 14},
		{Title: "HEALTH", Width: 9, Prio: 1},
		{Title: cpu, Width: 6, Right: true},
		{Title: "CPU/LIMIT", Width: 13, Prio: 2},
		{Title: "HISTORY", Width: SparkWidth, Prio: 8},
		{Title: "MEM", Width: 6, Right: true},
		{Title: "MEM/LIMIT", Width: 13, Prio: 3},
		{Title: "NET rx/tx", Width: 11, Right: true, Prio: 5},
		{Title: "DISK r/w", Width: 11, Right: true, Prio: 6},
		{Title: "PSI", Width: 4, Right: true, Prio: 7},
		{Title: "PIDS", Width: 7, Right: true, Prio: 4},
		{Title: "PUB", Width: 3, Right: true, Prio: 4},
	}
}

// Grid returns the cells of a container row for ContainerCols. With bars the
// limit columns draw usage bars, otherwise percentages as text. history is
// the row's recent CPU usage, oldest first.
func (c *Cells) Grid(bars bool, history []float64) []Cell {
	name := Text(c.Name)
	if c.Group {
		name = Styled(c.Name, Bold)
	}
	cpuFlag, memFlag := c.flags()
	return []Cell{
		name,
		Text(c.State),
		Styled(c.Health, healthStyle(c.Health)),
		Text(c.CPU),
		limitCell(bars, c.CPUFrac, c.CPULimit, cpuFlag),
		Styled(sparkline(history, 10), Dim),
		Text(c.Mem),
		limitCell(bars, c.MemFrac, c.MemLimit, memFlag),
		unknownDim(c.Net),
		Text(c.Disk),
		Styled(c.PSI, c.PSIStyle),
		Text(c.Pids),
		Styled(c.Published, Warn),
	}
}

func healthStyle(health string) Style {
	switch health {
	case "healthy":
		return Good
	case "starting":
		return Warn
	case "unhealthy":
		return Bad
	}
	return Plain
}

func limitCell(bars bool, frac float64, limit, flag string) Cell {
	if !bars {
		return Text(limitText(frac, limit, flag))
	}
	var cell Cell
	switch {
	case limit == "":
	case frac < 0:
		cell = Cell{{Text: strings.Repeat(" ", barWidth+1) + limit}}
	default:
		filled, empty := bar(frac)
		cell = Cell{{filled, Level(frac)}, {empty, Dim}, {" " + limit, Plain}}
	}
	if flag != "" {
		if len(cell) > 0 {
			flag = " " + flag
		}
		cell = append(cell, Span{flag, Bad})
	}
	return cell
}
