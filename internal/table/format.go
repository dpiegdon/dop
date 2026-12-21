package table

import (
	"fmt"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
)

// Column widths shared by the TUI and the batch output. The name column
// takes whatever is left.
const (
	WState    = 15
	WHealth   = 9
	WCPU      = 6
	WLimit    = 13
	WMem      = 6
	WRatePair = 11
	WPids     = 8
	MinName   = 16
)

// fixedWidth is the width of everything but the name column, including the
// nine separating spaces.
const fixedWidth = WState + WHealth + WCPU + WLimit + WMem + WLimit + 2*WRatePair + WPids + 9

// MinWidth is the narrowest table that shows every column.
const MinWidth = fixedWidth + MinName

// Cells holds the formatted text of one row, column by column.
type Cells struct {
	Name, State      string
	Health           string // "", healthy, unhealthy or starting
	CPU, CPULimit    string
	Mem, MemLimit    string
	Net, Disk, Pids  string
	CPUFrac, MemFrac float64 // usage as a fraction of the limit, -1 without one
	Throttled, OOM   bool
	Dim              bool // not running: nothing to measure
}

// Format returns the text of row at time now.
func Format(r *Row, now time.Time) Cells {
	m := &r.Metrics
	c := Cells{Name: treeName(r), CPUFrac: -1, MemFrac: -1}
	if r.Kind == RowGroup {
		c.State = fmt.Sprintf("%d/%d up", r.Running, r.Total)
		c.Health = r.Health
	} else {
		c.Health = r.Container.Health
		c.State = State(r, now)
		c.Dim = !r.Container.Running()
	}
	if !m.OK {
		return c
	}
	if m.HasRates {
		c.CPU = fmt.Sprintf("%.0f%%", m.CPUPercent)
		c.Disk = Bytes(m.DiskRead) + "/" + Bytes(m.DiskWrite)
		if m.NetOK {
			c.Net = Bytes(m.NetRx) + "/" + Bytes(m.NetTx)
		}
	}
	if r.Kind == RowContainer && r.Container.NetworkMode == "host" {
		c.Net = "host"
	}
	c.Mem = Bytes(float64(m.MemUsage))
	c.Pids = fmt.Sprint(m.Pids)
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
	if m.PidsLimit > 0 {
		c.Pids = fmt.Sprintf("%d/%d", m.Pids, m.PidsLimit)
	}
	return c
}

func treeName(r *Row) string {
	switch {
	case r.Kind == RowGroup && r.Collapsed:
		return "▶ " + r.Name
	case r.Kind == RowGroup:
		return "▼ " + r.Name
	case r.Depth == 0:
		return r.Name
	case r.Last:
		return "  └ " + r.Name
	}
	return "  ├ " + r.Name
}

// State describes a container's lifecycle state in a few characters.
func State(r *Row, now time.Time) string {
	c := r.Container
	var s string
	switch {
	case c.State == "running":
		s = "up " + Duration(now.Sub(c.StartedAt))
	case c.State == "exited":
		s = fmt.Sprintf("exited (%d)", c.ExitCode)
	default:
		s = c.State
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

// Bytes formats a byte count or byte rate in at most four characters plus a
// binary unit suffix, like "0", "980", "1.2K", "410M" or "1.5G".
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

func trimFloat(f float64) string {
	s := fmt.Sprintf("%.2f", f)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// Pad fits s into exactly width terminal cells, truncating with an ellipsis
// or padding with spaces; right aligns when right is set.
func Pad(s string, width int, right bool) string {
	if width <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) > width {
		s = runewidth.Truncate(s, width, "…")
	}
	if right {
		return runewidth.FillLeft(s, width)
	}
	return runewidth.FillRight(s, width)
}

// NameWidth returns the width of the name column in a table total cells wide.
func NameWidth(total int) int {
	if w := total - fixedWidth; w > MinName {
		return w
	}
	return MinName
}

// Header returns the column titles laid out like Line.
func Header(nameWidth int) string {
	return join(nameWidth, "NAME", "STATE", "HEALTH", "CPU%", "CPU/LIMIT", "MEM", "MEM/LIMIT", "NET rx/tx", "DISK r/w", "PIDS")
}

// Line lays out one row; cpuLimit and memLimit are the already rendered
// limit cells, which differ between the TUI (bars) and batch output (text).
func Line(c *Cells, nameWidth int, cpuLimit, memLimit string) string {
	return join(nameWidth, c.Name, c.State, c.Health, c.CPU, cpuLimit, c.Mem, memLimit, c.Net, c.Disk, c.Pids)
}

func join(nameWidth int, name, state, health, cpu, cpuLimit, mem, memLimit, net, disk, pids string) string {
	return strings.Join([]string{
		Pad(name, nameWidth, false),
		Pad(state, WState, false),
		Pad(health, WHealth, false),
		Pad(cpu, WCPU, true),
		Pad(cpuLimit, WLimit, false),
		Pad(mem, WMem, true),
		Pad(memLimit, WLimit, false),
		Pad(net, WRatePair, true),
		Pad(disk, WRatePair, true),
		Pad(pids, WPids, true),
	}, " ")
}

// LimitText renders usage against a limit as plain text, like "31% of 2"
// with an optional one-character flag appended.
func LimitText(frac float64, limit, flag string) string {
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

// Flags returns the one-character markers for the CPU and memory limit
// cells: "T" when CPU was throttled since the last sample, "!" when the
// container has had OOM kills.
func (c *Cells) Flags() (cpu, mem string) {
	if c.Throttled {
		cpu = "T"
	}
	if c.OOM {
		mem = "!"
	}
	return cpu, mem
}
