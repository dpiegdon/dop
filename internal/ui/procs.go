package ui

import (
	"fmt"
	"strconv"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

// procs lists the processes inside one container.
type procs struct {
	id      string
	name    string // last known, kept when the container goes away
	focused bool   // the collector was asked for this container's processes

	entry *table.Entry // nil when the container is gone
	// notice explains why there are no rows to show, "" when there are.
	notice string

	opts   table.ProcOptions
	rows   []table.ProcRow
	cols   []table.Col
	list   list
	scroll hscroll
	filter filter
}

func newProcs(containerID string) screen {
	return &procs{id: containerID, name: table.ShortID(containerID), opts: table.ProcOptions{Tree: true}}
}

func (s *procs) refresh(m *Model) {
	if !s.focused {
		s.focused = true
		setFocus(m, s.id)
	}
	s.entry = nil
	for i := range m.snap.Entries {
		if e := &m.snap.Entries[i]; e.C.ID == s.id {
			s.entry = e
			s.name = e.C.Name
			break
		}
	}
	s.rows = nil
	s.notice = s.unavailable(m)
	if s.notice != "" {
		return
	}
	s.opts.Filter = s.filter.text
	s.opts.Totals = m.totals
	s.opts.Threads = m.threads
	s.rows = table.BuildProcs(m.snap.Procs, s.opts)
	s.cols = s.scroll.fit(table.ProcColsFor(m.totals.Mode), m.width)
	keys := make([]string, len(s.rows))
	for i := range s.rows {
		keys[i] = s.rows[i].Key
	}
	s.list.sync(keys, m.bodyHeight())
}

// unavailable says why the snapshot has no process list, "" if it has one.
func (s *procs) unavailable(m *Model) string {
	switch {
	case s.entry == nil:
		return "container is gone"
	case !s.entry.C.Running():
		return "container is not running"
	case m.snap.ProcsFor != s.id:
		return "loading…"
	case !m.snap.ProcsOK:
		return "process list is not available for this container (its cgroup could not be read)"
	}
	return ""
}

func (s *procs) close(m *Model) { setFocus(m, "") }

func setFocus(m *Model, containerID string) {
	if m.deps.SetFocus != nil {
		m.deps.SetFocus(containerID)
	}
}

func (s *procs) capturing() bool { return s.filter.typing }

func (s *procs) key(m *Model, msg tea.KeyMsg) (bool, tea.Cmd) {
	switch {
	case s.filter.key(msg):
	case s.list.navigate(msg, m.bodyHeight()):
	case s.scroll.key(msg):
	default:
		switch msg.String() {
		case "i":
			m.push(newDetail(docker.KindContainer, s.id))
			return true, nil
		case "l":
			m.push(newLogs(s.id))
			return true, nil
		case ">", ".":
			s.opts.Sort = s.opts.Sort.Next()
		case "<", ",":
			s.opts.Sort = s.opts.Sort.Prev()
		case "r":
			s.opts.Reverse = !s.opts.Reverse
		case "t":
			s.opts.Tree = !s.opts.Tree
		case "T":
			m.threads = !m.threads
			if m.deps.SetThreads != nil {
				m.deps.SetThreads(m.threads)
			}
		default:
			return false, nil
		}
	}
	s.refresh(m)
	return true, nil
}

// arrow is "↑" when rows ascend in the sort column, "↓" when they descend.
func (s *procs) arrow() string {
	if (s.opts.Sort == table.ProcPID || s.opts.Sort == table.ProcName) != s.opts.Reverse {
		return "↑"
	}
	return "↓"
}

// sortBy sorts by the column called title, or reverses the order if that
// is the sort column already; false if the column does not sort.
func (s *procs) sortBy(title string) bool {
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

func (s *procs) sortColumn() ([]table.Col, string, string) {
	return s.cols, s.opts.Sort.Title(s.opts.Totals.Mode), s.arrow()
}

func (s *procs) title(m *Model) string {
	t := fmt.Sprintf("dop  %s  processes", table.Clean(s.name))
	if s.notice == "" {
		t += fmt.Sprintf("   %d processes", len(m.snap.Procs))
	}
	for _, u := range s.usage() {
		t += "   " + u.label + " " + u.text
	}
	t += fmt.Sprintf("   sort: %s%s", s.opts.Sort, s.arrow()) + m.limited()
	if !s.opts.Tree {
		t += "   flat"
	}
	if m.threads {
		t += "   threads"
	}
	return t + m.totalsNote()
}

// usageNote is a usage of the container for the title; frac is the share
// of its limit, negative without one.
type usageNote struct {
	label, text string
	frac        float64
}

// usage returns the container's CPU, memory and tasks with their limits.
func (s *procs) usage() []usageNote {
	if s.entry == nil || !s.entry.M.OK {
		return nil
	}
	m := &s.entry.M
	var out []usageNote
	if m.HasRates {
		u := usageNote{"CPU", fmt.Sprintf("%.0f%%", m.CPUPercent), -1}
		if m.CPULimit > 0 {
			u.text += fmt.Sprintf(" of %s cores", strconv.FormatFloat(m.CPULimit, 'g', 3, 64))
			u.frac = m.CPUPercent / 100 / m.CPULimit
		}
		out = append(out, u)
	}
	mem := usageNote{"MEM", table.Bytes(float64(m.MemUsage)), -1}
	if m.MemLimit > 0 {
		mem.text += "/" + table.Bytes(float64(m.MemLimit))
		mem.frac = float64(m.MemUsage) / float64(m.MemLimit)
	}
	out = append(out, mem)
	if m.PidsLimit > 0 {
		out = append(out, usageNote{"PIDS", fmt.Sprintf("%d/%d", m.Pids, m.PidsLimit), float64(m.Pids) / float64(m.PidsLimit)})
	}
	return out
}

// marks colours the usages that have a limit, like the limit bars.
func (s *procs) marks(*Model) []titleMark {
	var out []titleMark
	for _, u := range s.usage() {
		if u.frac >= 0 {
			out = append(out, titleMark{u.text, table.Level(u.frac)})
		}
	}
	return out
}

func (s *procs) header(*Model) string {
	if s.notice != "" {
		return ""
	}
	return table.HeaderLine(s.cols)
}

func (s *procs) help(*Model) string {
	return s.filter.help("? help  ↑↓ move  <> sort  t tree  T threads  / filter  a totals  l logs  i details  q back")
}

func (s *procs) lines(m *Model, height int) []string {
	if s.notice != "" {
		return []string{styled(table.Dim, m.fit(s.notice))}
	}
	var out []string
	for i := s.list.offset; i < len(s.rows) && len(out) < height; i++ {
		out = append(out, m.row(s.cols, s.rows[i].Grid(), table.Plain, s.list.is(i)))
	}
	return out
}
