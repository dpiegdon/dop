package batch

import (
	"fmt"
	"io"
	"strings"

	"github.com/dpiegdon/dop/internal/table"
)

// WriteProcs prints the processes of the container the snapshot carries them
// for.
func WriteProcs(w io.Writer, snap table.Snapshot, opts table.ProcOptions) error {
	name, found := snap.ProcsFor, false
	for _, e := range snap.Entries {
		if e.C.ID == snap.ProcsFor {
			name, found = e.C.Name, true
			break
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "dop %s   %s   %d processes\n", snap.Time.Format("15:04:05"), name, len(snap.Procs))
	if snap.Err != nil {
		fmt.Fprintf(&b, "error: %v\n", snap.Err)
	}
	if found && snap.ProcsOK {
		cols := table.Fit(table.ProcCols(), Width)
		b.WriteString(strings.TrimRight(table.HeaderLine(cols), " "))
		b.WriteByte('\n')
		rows := table.BuildProcs(snap.Procs, opts)
		for i := range rows {
			b.WriteString(strings.TrimRight(table.Line(cols, rows[i].Grid(), table.Plain, nil), " "))
			b.WriteByte('\n')
		}
	} else {
		b.WriteString("process list not available\n")
	}
	b.WriteByte('\n')
	_, err := io.WriteString(w, b.String())
	return err
}
