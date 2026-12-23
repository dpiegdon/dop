// Package batch prints snapshots as plain text or JSON, for pipes and logs.
package batch

import (
	"fmt"
	"io"
	"strings"

	"github.com/dpiegdon/dop/internal/table"
)

// lineWidth is the width tables are laid out for.
const lineWidth = 140

// Summary returns the one-line host and container overview.
func Summary(snap table.Snapshot) string {
	running := 0
	for _, e := range snap.Entries {
		if e.C.Running() {
			running++
		}
	}
	counts := fmt.Sprintf("%d containers (%d running)", len(snap.Entries), running)
	if HostUsage(snap) == nil {
		// The stats API does not report host usage, only its size.
		return fmt.Sprintf("%s   %d cores   %s RAM", counts, snap.Host.CPUs, table.Bytes(float64(snap.Host.MemTotal)))
	}
	u := HostUsage(snap)
	return fmt.Sprintf("%s   CPU %s   MEM %s", counts, u[0].Text, u[1].Text)
}

// Usage is a part of Summary with the fraction in use.
type Usage struct {
	Text string
	Frac float64
}

// HostUsage returns the host's CPU and memory usage as Summary words them,
// nil when they are not known.
func HostUsage(snap table.Snapshot) []Usage {
	h := snap.Host
	if snap.Fallback || h.CPUs == 0 || h.MemTotal == 0 {
		return nil
	}
	return []Usage{
		{fmt.Sprintf("%.1f of %d cores", h.CPUPercent/100, h.CPUs), h.CPUPercent / 100 / float64(h.CPUs)},
		{table.Bytes(float64(h.MemUsed)) + "/" + table.Bytes(float64(h.MemTotal)), float64(h.MemUsed) / float64(h.MemTotal)},
	}
}

// Write prints one snapshot as a table of containers.
func Write(w io.Writer, snap table.Snapshot, opts table.Options) error {
	var b strings.Builder
	fmt.Fprintf(&b, "dop %s   %s\n", snap.Time.Format("15:04:05"), Summary(snap))
	if snap.Err != nil {
		fmt.Fprintf(&b, "error: %s\n", table.Clean(snap.Err.Error()))
	}
	rows := table.Build(snap, opts)
	cols := table.ContainerColsOf(table.Rates, rows)
	for i := range cols {
		if cols[i].Title == "HISTORY" {
			cols[i].Width = 0 // a single reading has no history
		}
	}
	cols = table.Fit(cols, lineWidth)
	writeLine(&b, table.HeaderLine(cols))
	for i := range rows {
		c := table.Format(&rows[i], snap.Time)
		writeLine(&b, table.Line(cols, c.Grid(false, nil), table.Plain, nil))
	}
	b.WriteByte('\n')
	_, err := io.WriteString(w, b.String())
	return err
}

// writeLine writes line without its trailing padding.
func writeLine(b *strings.Builder, line string) {
	b.WriteString(strings.TrimRight(line, " "))
	b.WriteByte('\n')
}
