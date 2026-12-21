// Package batch prints snapshots as plain text, for pipes and logs.
package batch

import (
	"fmt"
	"io"
	"strings"

	"github.com/dpiegdon/dop/internal/table"
)

// Width is the line width of batch output; there is no terminal to fit.
const Width = 140

// Summary returns the one-line host and container overview.
func Summary(snap table.Snapshot) string {
	running := 0
	for _, e := range snap.Entries {
		if e.C.Running() {
			running++
		}
	}
	return fmt.Sprintf("%d containers (%d running)   CPU %.1f of %d cores   MEM %s/%s",
		len(snap.Entries), running, snap.Host.CPUPercent/100, snap.Host.CPUs,
		table.Bytes(float64(snap.Host.MemUsed)), table.Bytes(float64(snap.Host.MemTotal)))
}

// Write prints one snapshot.
func Write(w io.Writer, snap table.Snapshot, opts table.Options) error {
	var b strings.Builder
	fmt.Fprintf(&b, "dop %s   %s\n", snap.Time.Format("15:04:05"), Summary(snap))
	if snap.Err != nil {
		fmt.Fprintf(&b, "error: %v\n", snap.Err)
	}
	nameWidth := table.NameWidth(Width)
	b.WriteString(strings.TrimRight(table.Header(nameWidth), " "))
	b.WriteByte('\n')
	rows := table.Build(snap, opts)
	for i := range rows {
		c := table.Format(&rows[i], snap.Time)
		cpuFlag, memFlag := c.Flags()
		line := table.Line(&c, nameWidth,
			table.LimitText(c.CPUFrac, c.CPULimit, cpuFlag),
			table.LimitText(c.MemFrac, c.MemLimit, memFlag))
		b.WriteString(strings.TrimRight(line, " "))
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	_, err := io.WriteString(w, b.String())
	return err
}
