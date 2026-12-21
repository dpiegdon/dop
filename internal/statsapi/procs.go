package statsapi

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dpiegdon/dop/internal/sample"
)

// psArgs selects the ps columns Processes needs. The command must be last, as
// the daemon splits the other columns at white space.
const psArgs = "-eo pid,ppid,uid,stat,nlwp,rss,args"

// Processes lists the processes of a container, sorted by PID. PIDs are those
// of the daemon's machine. Rates are not available. It returns false if the
// daemon does not answer or its ps lacks the needed columns.
func (s *Source) Processes(now time.Time, t sample.Target) ([]sample.Process, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	titles, rows, err := s.client.Top(ctx, t.ID, psArgs)
	if err != nil {
		return nil, false
	}

	pid := column(titles, "PID")
	ppid := column(titles, "PPID")
	uid := column(titles, "UID")
	stat := column(titles, "STAT", "S")
	nlwp := column(titles, "NLWP")
	rss := column(titles, "RSS")
	command := column(titles, "COMMAND", "ARGS", "CMD")
	if min(pid, ppid, uid, stat, nlwp, rss, command) < 0 {
		return nil, false
	}

	procs := make([]sample.Process, 0, len(rows))
	for _, row := range rows {
		if len(row) < len(titles) {
			continue
		}
		p := sample.Process{UID: -1, State: '?'}
		if p.Pid, err = strconv.Atoi(row[pid]); err != nil {
			continue
		}
		p.PPid, _ = strconv.Atoi(row[ppid])
		if n, err := strconv.Atoi(row[uid]); err == nil {
			p.UID = n
		}
		if row[stat] != "" {
			p.State = row[stat][0]
		}
		p.Threads, _ = strconv.Atoi(row[nlwp])
		if kib, err := strconv.ParseUint(row[rss], 10, 54); err == nil {
			p.RSS = kib * 1024
		}
		p.Comm, p.Cmdline = splitCommand(row[command])
		procs = append(procs, p)
	}
	slices.SortFunc(procs, func(a, b sample.Process) int { return cmp.Compare(a.Pid, b.Pid) })
	return procs, true
}

// column returns the index of the first of names found in titles, ignoring
// case, or -1.
func column(titles []string, names ...string) int {
	for _, name := range names {
		for i, title := range titles {
			if strings.EqualFold(strings.TrimSpace(title), name) {
				return i
			}
		}
	}
	return -1
}

// splitCommand returns the short name and the command line for ps's args
// column.
func splitCommand(args string) (comm, cmdline string) {
	args = strings.TrimSpace(args)
	words := strings.Fields(args)
	if len(words) == 0 {
		return "", ""
	}
	first := words[0]
	// ps shows processes without a command line, that is kernel threads
	// and zombies, as "[comm]" or "[comm] <defunct>".
	if len(first) > 2 && first[0] == '[' && first[len(first)-1] == ']' &&
		(len(words) == 1 || len(words) == 2 && words[1] == "<defunct>") {
		return first[1 : len(first)-1], ""
	}
	return path.Base(first), args
}
