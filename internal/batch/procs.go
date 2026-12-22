package batch

import (
	"fmt"
	"io"
	"strings"

	"github.com/dpiegdon/dop/internal/table"
)

// WriteProcs prints the processes of the container snap.ProcsFor.
func WriteProcs(w io.Writer, snap table.Snapshot, opts table.ProcOptions) error {
	name, found := snap.ProcsFor, false
	for _, e := range snap.Entries {
		if e.C.ID == snap.ProcsFor {
			name, found = e.C.Name, true
			break
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "dop %s   %s   %d processes\n", snap.Time.Format("15:04:05"), table.Clean(name), len(snap.Procs))
	if snap.Err != nil {
		fmt.Fprintf(&b, "error: %s\n", table.Clean(snap.Err.Error()))
	}
	if found && snap.ProcsOK {
		cols := table.Fit(table.ProcCols(), lineWidth)
		writeLine(&b, table.HeaderLine(cols))
		rows := table.BuildProcs(snap.Procs, opts)
		for i := range rows {
			writeLine(&b, table.Line(cols, rows[i].Grid(), table.Plain, nil))
		}
	} else {
		b.WriteString("process list not available\n")
	}
	b.WriteByte('\n')
	_, err := io.WriteString(w, b.String())
	return err
}
