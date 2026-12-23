package ui

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/batch"
	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

// containers is the container table grouped by compose project.
type containers struct {
	opts   table.Options
	rows   []table.Row
	cols   []table.Col
	list   list
	scroll hscroll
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

func newContainers(opts table.Options) screen {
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
	s.opts.Totals = m.totals
	s.rows = table.Build(s.marked(m.snap), s.opts)
	s.cols = s.scroll.fit(table.ContainerColsOf(m.totals.Mode, s.rows), m.width)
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
	maps.DeleteFunc(s.history, func(id string, _ []float64) bool { return !live[id] })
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
	maps.DeleteFunc(s.throttledAt, func(id string, _ time.Time) bool { return !live[id] })
	maps.DeleteFunc(s.oomSeen, func(id string, _ uint64) bool { return !live[id] })
	snap.Entries = entries
	return snap
}

// acknowledge clears the OOM marker of the row at the cursor (for a group,
// of its members), or of every container when the cursor is hidden.
func (s *containers) acknowledge(m *Model) {
	r := s.current()
	for _, e := range m.snap.Entries {
		if e.M.OK && (r == nil || r.Container == e.C || slices.Contains(r.Members, e.C.ID)) {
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
	switch {
	case s.filter.key(msg):
	case s.list.navigate(msg, m.bodyHeight()):
	case s.scroll.key(msg):
	default:
		switch msg.String() {
		case " ":
			s.fold()
		case "enter":
			if r := s.current(); r != nil && r.Kind == table.RowContainer {
				m.push(newProcs(r.Container.ID))
				return true, nil
			}
			s.fold()
		case "i":
			if r := s.current(); r != nil && r.Kind == table.RowContainer {
				m.push(newDetail(docker.KindContainer, r.Container.ID))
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
		case "t", "f":
			s.opts.Flat = !s.opts.Flat
		case "o":
			s.opts.RunningOnly = !s.opts.RunningOnly
		case "c":
			s.acknowledge(m)
		default:
			return false, nil
		}
	}
	s.refresh(m)
	return true, nil
}

// current returns the row at the cursor, nil when there is none.
func (s *containers) current() *table.Row {
	if i := s.list.index(); i >= 0 {
		return &s.rows[i]
	}
	return nil
}

// fold toggles the group the row at the cursor is or belongs to.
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

// sortBy sorts by the column called title, or reverses the order if that
// is the sort column already; false if the column does not sort.
func (s *containers) sortBy(title string) bool {
	mode := s.opts.Totals.Mode
	if s.opts.Sort.Title(mode) == title {
		s.opts.Reverse = !s.opts.Reverse
		return true
	}
	for k := s.opts.Sort.Next(); k != s.opts.Sort; k = k.Next() {
		if k.Title(mode) == title {
			s.opts.Sort, s.opts.Reverse = k, false
			return true
		}
	}
	return false
}

func (s *containers) sortColumn() ([]table.Col, string, string) {
	return s.cols, s.opts.Sort.Title(s.opts.Totals.Mode), s.arrow()
}

func (s *containers) title(m *Model) string {
	return m.withTabs(func(tabs string) string {
		t := fmt.Sprintf("dop  %s  %s  sort: %s%s", tabs, batch.Summary(m.snap), s.opts.Sort, s.arrow())
		if m.snap.Fallback {
			t += "  (stats API)"
		}
		t += m.limited()
		if s.opts.RunningOnly {
			t += "  running only"
		}
		t += m.totalsNote()
		return t
	})
}

func (s *containers) header(*Model) string { return table.HeaderLine(s.cols) }

func (s *containers) help(*Model) string {
	return s.filter.help("? help  enter procs  l logs  i details  space fold  <> sort  / filter  a totals  e events  q quit")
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
