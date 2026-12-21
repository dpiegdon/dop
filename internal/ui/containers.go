package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/batch"
	"github.com/dpiegdon/dop/internal/table"
)

// containers is the container table grouped by compose project.
type containers struct {
	opts   table.Options
	rows   []table.Row
	cols   []table.Col
	list   list
	filter filter
	// history is the recent CPU usage of each container, oldest first.
	history map[string][]float64
	seen    int64 // UnixNano of the snapshot history was last fed from
	// throttledAt is when each container was last seen throttled; oomSeen
	// the OOM kill count the user has acknowledged.
	throttledAt map[string]time.Time
	oomSeen     map[string]uint64
}

// throttleHold is how long the throttle marker stays after throttling ends.
const throttleHold = 10 * time.Second

func newContainers(opts table.Options) *containers {
	if opts.Collapsed == nil {
		opts.Collapsed = map[string]bool{}
	}
	return &containers{
		opts: opts, filter: filter{text: opts.Filter}, history: map[string][]float64{},
		throttledAt: map[string]time.Time{}, oomSeen: map[string]uint64{},
	}
}

func (s *containers) refresh(m *Model) {
	s.record(m)
	s.opts.Filter = s.filter.text
	s.rows = table.Build(s.marked(m.snap), s.opts)
	s.cols = table.Fit(table.ContainerCols(), m.width)
	keys := make([]string, len(s.rows))
	for i := range s.rows {
		keys[i] = s.rows[i].Key
	}
	s.list.sync(keys, m.bodyHeight())
}

// record appends each new snapshot's CPU usage to the histories.
func (s *containers) record(m *Model) {
	stamp := m.snap.Time.UnixNano()
	if stamp == s.seen {
		return
	}
	s.seen = stamp
	live := make(map[string]bool, len(m.snap.Entries))
	for _, e := range m.snap.Entries {
		if !e.M.OK || !e.M.HasRates {
			continue
		}
		live[e.C.ID] = true
		h := append(s.history[e.C.ID], e.M.CPUPercent)
		if len(h) > table.SparkWidth {
			h = h[len(h)-table.SparkWidth:]
		}
		s.history[e.C.ID] = h
	}
	for id := range s.history {
		if !live[id] {
			delete(s.history, id)
		}
	}
}

// marked returns snap with the markers as the table shows them: throttling
// held for throttleHold, OOM kills counted from the last acknowledgement.
func (s *containers) marked(snap table.Snapshot) table.Snapshot {
	entries := make([]table.Entry, len(snap.Entries))
	live := make(map[string]bool, len(entries))
	for i, e := range snap.Entries {
		id := e.C.ID
		live[id] = true
		if e.M.Throttled > 0 {
			s.throttledAt[id] = snap.Time
		} else if at, ok := s.throttledAt[id]; ok && e.M.OK && snap.Time.Sub(at) < throttleHold {
			e.M.Throttled = 1
		}
		if e.M.OK {
			// A restarted container counts from zero again.
			seen := min(s.oomSeen[id], e.M.OOMKills)
			s.oomSeen[id] = seen
			e.M.OOMKills -= seen
		}
		entries[i] = e
	}
	for id := range s.throttledAt {
		if !live[id] {
			delete(s.throttledAt, id)
		}
	}
	for id := range s.oomSeen {
		if !live[id] {
			delete(s.oomSeen, id)
		}
	}
	snap.Entries = entries
	return snap
}

// acknowledge clears the OOM marker of the row at the cursor (for a group,
// of its members), or of every container when the cursor is hidden.
func (s *containers) acknowledge(m *Model) {
	ids := map[string]bool{}
	if r := s.current(); r != nil {
		for _, id := range r.Members {
			ids[id] = true
		}
		if r.Kind == table.RowContainer {
			ids[r.Container.ID] = true
		}
	}
	for _, e := range m.snap.Entries {
		if e.M.OK && (s.list.index() < 0 || ids[e.C.ID]) {
			s.oomSeen[e.C.ID] = e.M.OOMKills
		}
	}
}

// historyOf returns the CPU history of a row; for a group, the sum of its
// members aligned at the newest sample.
func (s *containers) historyOf(r *table.Row) []float64 {
	if r.Kind == table.RowContainer {
		return s.history[r.Container.ID]
	}
	var sum []float64
	for _, id := range r.Members {
		h := s.history[id]
		if len(h) > len(sum) {
			sum = append(make([]float64, len(h)-len(sum)), sum...)
		}
		for i, v := range h {
			sum[len(sum)-len(h)+i] += v
		}
	}
	return sum
}

func (s *containers) capturing() bool { return s.filter.typing }

func (s *containers) key(m *Model, msg tea.KeyMsg) (bool, tea.Cmd) {
	used := true
	switch {
	case s.filter.key(msg):
	case s.list.navigate(msg, m.bodyHeight()):
	default:
		switch msg.String() {
		case " ":
			s.fold()
		case "enter", "right":
			if r := s.current(); r != nil && r.Kind == table.RowContainer {
				m.push(newProcs(r.Container.ID))
				return true, nil
			}
			s.fold()
		case "i":
			if r := s.current(); r != nil && r.Kind == table.RowContainer {
				m.push(newDetail("container", r.Container.ID))
				return true, nil
			}
		case "l":
			if r := s.current(); r != nil {
				if r.Kind == table.RowContainer {
					m.push(newLogs(r.Container.ID))
				} else {
					m.push(newGroupLogs(r.Group, r.Members))
				}
				return true, nil
			}
		case ">", ".":
			s.opts.Sort = s.opts.Sort.Next()
		case "<", ",":
			s.opts.Sort = s.opts.Sort.Prev()
		case "r":
			s.opts.Reverse = !s.opts.Reverse
		case "t":
			s.opts.Flat = !s.opts.Flat
		case "o":
			s.opts.RunningOnly = !s.opts.RunningOnly
		case "c":
			s.acknowledge(m)
		default:
			used = false
		}
	}
	if used {
		s.refresh(m)
	}
	return used, nil
}

func (s *containers) current() *table.Row {
	if i := s.list.index(); i >= 0 {
		return &s.rows[i]
	}
	return nil
}

// fold toggles the group at the cursor; from a container row, the group it
// is in.
func (s *containers) fold() {
	if r := s.current(); r != nil && !s.opts.Flat {
		s.opts.Collapsed[r.Group] = !s.opts.Collapsed[r.Group]
		s.list.follow("g:" + r.Group)
	}
}

// arrow is "↑" when rows ascend in the sort column, "↓" when they descend.
func (s *containers) arrow() string {
	if (s.opts.Sort == table.SortName) != s.opts.Reverse {
		return "↑"
	}
	return "↓"
}

func (s *containers) sortColumn() ([]table.Col, string, string) {
	title := [...]string{
		table.SortName: "NAME", table.SortCPU: "CPU%", table.SortMem: "MEM",
		table.SortNet: "NET rx/tx", table.SortDisk: "DISK r/w", table.SortPids: "PIDS",
	}[s.opts.Sort]
	return s.cols, title, s.arrow()
}

func (s *containers) title(m *Model) string {
	order := s.arrow()
	t := fmt.Sprintf("dop  %s  %s  sort: %s%s", m.tabs(), batch.Summary(m.snap), s.opts.Sort, order)
	if m.snap.Fallback {
		t += "  (stats API)"
	}
	if s.opts.RunningOnly {
		t += "  running only"
	}
	return t
}

func (s *containers) header(*Model) string { return table.HeaderLine(s.cols) }

func (s *containers) help(*Model) string {
	return s.filter.help("? help  ↑↓ move  enter processes  l logs  i inspect  space fold  <> sort  / filter  e events  q quit")
}

func (s *containers) lines(m *Model, height int) []string {
	var out []string
	for i := s.list.offset; i < len(s.rows) && len(out) < height; i++ {
		r := &s.rows[i]
		c := table.Format(r, m.snap.Time)
		base := table.Plain
		if c.Dim {
			base = table.Dim
		}
		if m.recent(r) {
			c.State = strings.TrimSpace(c.State) + " ●"
		}
		out = append(out, m.row(s.cols, c.Grid(true, s.historyOf(r)), base, s.list.is(i)))
	}
	return out
}

func (s *containers) deselect(m *Model) {
	s.list.hide()
	s.refresh(m)
}
