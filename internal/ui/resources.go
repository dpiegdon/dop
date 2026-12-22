package ui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

// resources is the list of networks, volumes or images.
type resources struct {
	kind    docker.Kind
	allCols []table.Col
	build   func(snap table.Snapshot, filter string, collapsed map[string]bool, tot table.Totals) []table.ResourceRow
	summary func(table.Snapshot) string
	grouped bool

	collapsed map[string]bool
	rows      []table.ResourceRow
	cols      []table.Col
	list      list
	filter    filter
}

func newNetworks() screen {
	return &resources{
		kind:      docker.KindNetwork,
		allCols:   table.NetworkCols(),
		build:     table.NetworkRowsFor,
		summary:   table.NetworkSummary,
		grouped:   true,
		collapsed: map[string]bool{},
	}
}

func newVolumes() screen {
	return &resources{
		kind:    docker.KindVolume,
		allCols: table.VolumeCols(),
		build: func(snap table.Snapshot, filter string, collapsed map[string]bool, _ table.Totals) []table.ResourceRow {
			return table.VolumeRows(snap, filter, collapsed)
		},
		summary:   table.VolumeSummary,
		grouped:   true,
		collapsed: map[string]bool{},
	}
}

func newImages() screen {
	return &resources{
		kind:    docker.KindImage,
		allCols: table.ImageCols(),
		build: func(snap table.Snapshot, filter string, _ map[string]bool, _ table.Totals) []table.ResourceRow {
			return table.ImageRows(snap, filter)
		},
		summary: table.ImageSummary,
	}
}

func (s *resources) refresh(m *Model) {
	s.rows = s.build(m.snap, s.filter.text, s.collapsed, m.totals)
	s.cols = table.Fit(s.allCols, m.width)
	keys := make([]string, len(s.rows))
	for i := range s.rows {
		keys[i] = s.rows[i].Key
	}
	s.list.sync(keys, m.bodyHeight())
}

func (s *resources) capturing() bool { return s.filter.typing }

func (s *resources) key(m *Model, msg tea.KeyMsg) (bool, tea.Cmd) {
	switch {
	case s.filter.key(msg):
	case s.list.navigate(msg, m.bodyHeight()):
	default:
		r := s.current()
		switch msg.String() {
		case " ":
			if !s.grouped {
				return false, nil
			}
			s.fold(r)
		case "enter", "right":
			if s.inspect(m, r) {
				return true, nil
			}
			s.fold(r)
		case "i":
			if s.inspect(m, r) {
				return true, nil
			}
		default:
			return false, nil
		}
	}
	s.refresh(m)
	return true, nil
}

// current returns the row at the cursor, nil when there is none.
func (s *resources) current() *table.ResourceRow {
	if i := s.list.index(); i >= 0 {
		return &s.rows[i]
	}
	return nil
}

// inspect opens the details of r and says whether r has any.
func (s *resources) inspect(m *Model, r *table.ResourceRow) bool {
	if r == nil || r.ID == "" {
		return false
	}
	m.push(newDetail(s.kind, r.ID))
	return true
}

// fold toggles the group r is or belongs to.
func (s *resources) fold(r *table.ResourceRow) {
	if r != nil && s.grouped {
		s.collapsed[r.Group] = !s.collapsed[r.Group]
		s.list.follow("g:" + r.Group)
	}
}

func (s *resources) title(m *Model) string {
	return m.withTabs(func(tabs string) string {
		t := fmt.Sprintf("dop  %s   %s", tabs, s.summary(m.snap))
		if s.kind == docker.KindNetwork {
			t += m.totalsNote()
		}
		return t
	})
}

func (s *resources) header(*Model) string { return table.HeaderLine(s.cols) }

func (s *resources) help(*Model) string {
	fold, totals := "", ""
	if s.grouped {
		fold = "space fold  "
	}
	if s.kind == docker.KindNetwork {
		totals = "a totals  "
	}
	return s.filter.help("? help  ↑↓ move  enter inspect  " + fold + "/ filter  " + totals + "tab views  q quit")
}

func (s *resources) lines(m *Model, height int) []string {
	var out []string
	for i := s.list.offset; i < len(s.rows) && len(out) < height; i++ {
		out = append(out, m.row(s.cols, s.rows[i].Cells, table.Plain, s.list.is(i)))
	}
	return out
}

func (s *resources) deselect(m *Model) {
	s.list.hide()
	s.refresh(m)
}
