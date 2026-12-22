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
	if snap.Fallback {
		// The stats API does not report host usage, only its size.
		return fmt.Sprintf("%s   %d cores   %s RAM", counts, snap.Host.CPUs, table.Bytes(float64(snap.Host.MemTotal)))
	}
	return fmt.Sprintf("%s   CPU %.1f of %d cores   MEM %s/%s", counts, snap.Host.CPUPercent/100, snap.Host.CPUs,
		table.Bytes(float64(snap.Host.MemUsed)), table.Bytes(float64(snap.Host.MemTotal)))
}

// Write prints one snapshot as a table of containers.
func Write(w io.Writer, snap table.Snapshot, opts table.Options) error {
	var b strings.Builder
	fmt.Fprintf(&b, "dop %s   %s\n", snap.Time.Format("15:04:05"), Summary(snap))
	if snap.Err != nil {
		fmt.Fprintf(&b, "error: %s\n", table.Clean(snap.Err.Error()))
	}
	cols := table.ContainerCols()
	for i := range cols {
		if cols[i].Title == "HISTORY" {
			cols[i].Width = 0 // a single reading has no history
		}
	}
	cols = table.Fit(cols, lineWidth)
	writeLine(&b, table.HeaderLine(cols))
	rows := table.Build(snap, opts)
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
