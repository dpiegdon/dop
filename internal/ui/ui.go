// Package ui is dop's interactive terminal interface.
package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/dpiegdon/dop/internal/batch"
	"github.com/dpiegdon/dop/internal/table"
)

// SnapshotMsg delivers fresh data to the model.
type SnapshotMsg table.Snapshot

var (
	styleTitle    = lipgloss.NewStyle().Bold(true)
	styleHeader   = lipgloss.NewStyle().Bold(true).Reverse(true)
	styleGroup    = lipgloss.NewStyle().Bold(true)
	styleDim      = lipgloss.NewStyle().Faint(true)
	styleSelected = lipgloss.NewStyle().Reverse(true)
	styleOK       = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	styleWarn     = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	styleBad      = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

const (
	barWidth = 5
	helpText = "↑↓ move  space fold  < > sort  i invert  / filter  t tree  o running only  q quit"
)

// Model is the bubbletea model of the container table.
type Model struct {
	snap table.Snapshot
	opts table.Options
	rows []table.Row

	// Once the user has moved it, the cursor follows a row by key, so it
	// stays on the same container while rows are re-sorted underneath it.
	// Until then cursorKey is empty and the cursor stays on the top row.
	cursorKey string
	cursor    int
	offset    int

	width, height int
	filtering     bool // typing into the filter
}

// New returns a model starting with opts.
func New(opts table.Options) Model {
	if opts.Collapsed == nil {
		opts.Collapsed = map[string]bool{}
	}
	return Model{opts: opts, width: 120, height: 30}
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.rebuild()
	case SnapshotMsg:
		m.snap = table.Snapshot(msg)
		m.rebuild()
	case tea.KeyMsg:
		// Keys typed or pasted quickly arrive as one message holding
		// several runes; handle them one by one, since an earlier one
		// may change what a later one means (such as "/" before text).
		if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Alt {
			var cmd tea.Cmd
			for _, r := range msg.Runes {
				m, cmd = m.oneKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
				if cmd != nil {
					return m, cmd
				}
			}
			return m, nil
		}
		return m.oneKey(msg)
	}
	return m, nil
}

func (m Model) oneKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	if m.filtering {
		m.filterKey(msg)
		return m, nil
	}
	return m.key(msg)
}

func (m *Model) filterKey(msg tea.KeyMsg) {
	switch msg.Type {
	case tea.KeyEnter:
		m.filtering = false
	case tea.KeyEsc, tea.KeyCtrlC:
		m.filtering = false
		m.opts.Filter = ""
	case tea.KeyBackspace:
		if r := []rune(m.opts.Filter); len(r) > 0 {
			m.opts.Filter = string(r[:len(r)-1])
		}
	case tea.KeyRunes, tea.KeySpace:
		m.opts.Filter += string(msg.Runes)
	}
	m.rebuild()
}

func (m Model) key(msg tea.KeyMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-m.bodyHeight())
	case "pgdown":
		m.move(m.bodyHeight())
	case "home", "g":
		m.move(-len(m.rows))
	case "end", "G":
		m.move(len(m.rows))
	case " ", "enter":
		// Folding works from a container row too: it folds its project.
		if m.cursor < len(m.rows) && !m.opts.Flat {
			r := m.rows[m.cursor]
			m.opts.Collapsed[r.Group] = !m.opts.Collapsed[r.Group]
			m.cursorKey = "g:" + r.Group
		}
	case ">", ".":
		m.opts.Sort = m.opts.Sort.Next()
	case "<", ",":
		m.opts.Sort = m.opts.Sort.Prev()
	case "i":
		m.opts.Reverse = !m.opts.Reverse
	case "t":
		m.opts.Flat = !m.opts.Flat
	case "o":
		m.opts.RunningOnly = !m.opts.RunningOnly
	case "/":
		m.filtering = true
	case "esc":
		m.opts.Filter = ""
	}
	m.rebuild()
	return m, nil
}

func (m *Model) move(delta int) {
	if len(m.rows) == 0 {
		return
	}
	m.cursor = min(max(m.cursor+delta, 0), len(m.rows)-1)
	m.cursorKey = m.rows[m.cursor].Key
}

// bodyHeight is the number of table rows that fit: the screen minus title,
// column header and footer, and minus the error line when there is one.
func (m *Model) bodyHeight() int {
	h := m.height - 3
	if m.snap.Err != nil {
		h--
	}
	return max(h, 1)
}

func (m *Model) rebuild() {
	m.rows = table.Build(m.snap, m.opts)
	found := false
	for i := range m.rows {
		if m.rows[i].Key == m.cursorKey {
			m.cursor, found = i, true
			break
		}
	}
	if !found {
		// The row under the cursor is gone, or the cursor is not
		// following a row yet; stay at the same position.
		m.cursor = min(m.cursor, max(len(m.rows)-1, 0))
		if len(m.rows) > 0 && m.cursorKey != "" {
			m.cursorKey = m.rows[m.cursor].Key
		}
	}
	body := m.bodyHeight()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+body {
		m.offset = m.cursor - body + 1
	}
	m.offset = max(min(m.offset, len(m.rows)-body), 0)
}

// View implements tea.Model.
func (m Model) View() string {
	var b strings.Builder
	b.WriteString(m.titleLine())
	b.WriteByte('\n')
	if m.snap.Err != nil {
		b.WriteString(styleBad.Render(table.Pad(fmt.Sprintf("docker: %v (retrying)", m.snap.Err), m.width, false)))
		b.WriteByte('\n')
	}
	nameWidth := table.NameWidth(m.width)
	b.WriteString(styleHeader.Render(m.fit(table.Header(nameWidth))))
	b.WriteByte('\n')

	body := m.bodyHeight()
	for i := m.offset; i < m.offset+body; i++ {
		if i < len(m.rows) {
			b.WriteString(m.rowLine(&m.rows[i], nameWidth, i == m.cursor))
		}
		b.WriteByte('\n')
	}
	b.WriteString(m.footerLine())
	return b.String()
}

// fit cuts or pads a plain line to the screen width.
func (m *Model) fit(s string) string { return table.Pad(s, m.width, false) }

func (m *Model) titleLine() string {
	order := "↓"
	if (m.opts.Sort == table.SortName) != m.opts.Reverse {
		order = "↑"
	}
	s := fmt.Sprintf("dop  %s   sort: %s%s", batch.Summary(m.snap), m.opts.Sort, order)
	if m.opts.RunningOnly {
		s += "   running only"
	}
	return styleTitle.Render(m.fit(s))
}

func (m *Model) footerLine() string {
	if m.filtering {
		return m.fit("filter: " + m.opts.Filter + "█   (enter keep, esc clear)")
	}
	s := helpText
	if m.opts.Filter != "" {
		s = "filter: " + m.opts.Filter + " (esc clears)   " + s
	}
	return styleDim.Render(m.fit(s))
}

func (m *Model) rowLine(r *table.Row, nameWidth int, selected bool) string {
	c := table.Format(r, m.snap.Time)
	cpuFlag, memFlag := c.Flags()
	if selected {
		// A selected line is drawn in one style; colours inside a
		// reversed line are unreadable on many terminals.
		line := table.Line(&c, nameWidth,
			plainBar(c.CPUFrac, c.CPULimit, cpuFlag), plainBar(c.MemFrac, c.MemLimit, memFlag))
		return styleSelected.Render(m.fit(line))
	}
	if m.width < table.MinWidth || c.Dim {
		line := m.fit(table.Line(&c, nameWidth,
			plainBar(c.CPUFrac, c.CPULimit, cpuFlag), plainBar(c.MemFrac, c.MemLimit, memFlag)))
		if c.Dim {
			return styleDim.Render(line)
		}
		return line
	}

	// Coloured cells contain escape sequences, so they are padded here
	// rather than by table.Line. The line cannot be cut afterwards, which
	// is why terminals narrower than the table get the plain form above.
	name := table.Pad(c.Name, nameWidth, false)
	if r.Kind == table.RowGroup {
		name = styleGroup.Render(name)
	}
	cells := []string{
		name,
		table.Pad(c.State, table.WState, false),
		healthStyle(c.Health).Render(table.Pad(c.Health, table.WHealth, false)),
		table.Pad(c.CPU, table.WCPU, true),
		colourBar(c.CPUFrac, c.CPULimit, cpuFlag),
		table.Pad(c.Mem, table.WMem, true),
		colourBar(c.MemFrac, c.MemLimit, memFlag),
		table.Pad(c.Net, table.WRatePair, true),
		table.Pad(c.Disk, table.WRatePair, true),
		table.Pad(c.Pids, table.WPids, true),
	}
	return strings.Join(cells, " ")
}

func healthStyle(health string) lipgloss.Style {
	switch health {
	case "healthy":
		return styleOK
	case "starting":
		return styleWarn
	case "unhealthy":
		return styleBad
	}
	return lipgloss.NewStyle()
}

// bar draws usage against a limit as filled and empty blocks.
func bar(frac float64) (filled, empty string) {
	n := int(frac*barWidth + 0.5)
	n = min(max(n, 0), barWidth)
	if n == 0 && frac > 0 {
		n = 1
	}
	return strings.Repeat("█", n), strings.Repeat("░", barWidth-n)
}

func plainBar(frac float64, limit, flag string) string {
	if limit == "" {
		return flag
	}
	if frac < 0 {
		return strings.TrimSpace(strings.Repeat(" ", barWidth+1) + limit + " " + flag)
	}
	filled, empty := bar(frac)
	return strings.TrimRight(filled+empty+" "+limit+" "+flag, " ")
}

func colourBar(frac float64, limit, flag string) string {
	flagCell := styleBad.Render(flag)
	if limit == "" {
		return flagCell + strings.Repeat(" ", table.WLimit-len(flag))
	}
	rest := table.Pad(limit, table.WLimit-barWidth-3, false) + " " + flagCell + strings.Repeat(" ", 1-len(flag))
	if frac < 0 {
		return strings.Repeat(" ", barWidth+1) + rest
	}
	style := styleOK
	switch {
	case frac >= 0.9:
		style = styleBad
	case frac >= 0.7:
		style = styleWarn
	}
	filled, empty := bar(frac)
	return style.Render(filled) + styleDim.Render(empty) + " " + rest
}
