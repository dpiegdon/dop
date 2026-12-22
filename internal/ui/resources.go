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
	keys    []table.ResourceKey
	build   func(table.Snapshot, table.ResourceOptions) []table.ResourceRow
	summary func(table.Snapshot) string
	grouped bool

	sort   int // index in keys
	opts   table.ResourceOptions
	rows   []table.ResourceRow
	cols   []table.Col
	list   list
	scroll hscroll
	filter filter
}

func newNetworks() screen {
	return &resources{
		kind:    docker.KindNetwork,
		allCols: table.NetworkCols(),
		keys:    table.NetworkKeys(),
		build:   table.NetworkRows,
		summary: table.NetworkSummary,
		grouped: true,
		opts:    table.ResourceOptions{Collapsed: map[string]bool{}},
	}
}

func newVolumes() screen {
	return &resources{
		kind:    docker.KindVolume,
		allCols: table.VolumeCols(),
		keys:    table.VolumeKeys(),
		build:   table.VolumeRows,
		summary: table.VolumeSummary,
		grouped: true,
		opts:    table.ResourceOptions{Collapsed: map[string]bool{}},
	}
}

func newImages() screen {
	return &resources{
		kind:    docker.KindImage,
		allCols: table.ImageCols(),
		keys:    table.ImageKeys(),
		build:   table.ImageRows,
		summary: table.ImageSummary,
	}
}

func (s *resources) refresh(m *Model) {
	s.opts.Sort = s.keys[s.sort].Sort
	s.opts.Filter = s.filter.text
	s.opts.Totals = m.totals
	s.rows = s.build(m.snap, s.opts)
	s.cols = s.scroll.fit(s.allCols, m.width)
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
	case s.scroll.key(msg):
	default:
		r := s.current()
		switch msg.String() {
		case " ":
			if !s.grouped {
				return false, nil
			}
			s.fold(r)
		case "enter":
			if s.inspect(m, r) {
				return true, nil
			}
			s.fold(r)
		case "i":
			if s.inspect(m, r) {
				return true, nil
			}
		case ">", ".":
			s.sort = (s.sort + 1) % len(s.keys)
		case "<", ",":
			s.sort = (s.sort + len(s.keys) - 1) % len(s.keys)
		case "r":
			s.opts.Reverse = !s.opts.Reverse
		case "u":
			if s.kind == docker.KindNetwork {
				return false, nil
			}
			s.opts.UnusedOnly = !s.opts.UnusedOnly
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
		s.opts.Collapsed[r.Group] = !s.opts.Collapsed[r.Group]
		s.list.follow("g:" + r.Group)
	}
}

// arrow is "↑" when rows ascend in the sort column, "↓" when they descend.
func (s *resources) arrow() string {
	if s.keys[s.sort].Sort.Ascending() != s.opts.Reverse {
		return "↑"
	}
	return "↓"
}

// sortBy sorts by the column called title, or reverses the order if that
// is the sort column already; false if the column does not sort.
func (s *resources) sortBy(title string) bool {
	for i, k := range s.keys {
		if k.Title == title {
			s.opts.Reverse = i == s.sort && !s.opts.Reverse
			s.sort = i
			return true
		}
	}
	return false
}

func (s *resources) sortColumn() ([]table.Col, string, string) {
	return s.cols, s.keys[s.sort].Title, s.arrow()
}

func (s *resources) title(m *Model) string {
	return m.withTabs(func(tabs string) string {
		t := fmt.Sprintf("dop  %s   %s", tabs, s.summary(m.snap))
		if s.sort != 0 || s.opts.Reverse {
			t += "  sort: " + s.keys[s.sort].Name + s.arrow()
		}
		if s.opts.UnusedOnly {
			t += "  unused only"
		}
		if s.kind == docker.KindNetwork {
			t += m.totalsNote()
		}
		return t
	})
}

func (s *resources) header(*Model) string { return table.HeaderLine(s.cols) }

func (s *resources) help(*Model) string {
	fold, own := "", "u unused  "
	if s.grouped {
		fold = "space fold  "
	}
	if s.kind == docker.KindNetwork {
		own = "a totals  "
	}
	return s.filter.help("? help  ↑↓ move  enter inspect  " + fold + "<> sort  / filter  " + own + "tab views  q quit")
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
