// Package ui is dop's interactive terminal interface.
//
// The interface is a stack of screens. At the bottom is one of the top-level
// lists (containers, networks, volumes, images); drilling into a row pushes
// a screen on top, and esc pops it again.
package ui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/batch"
	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

// SnapshotMsg delivers fresh data to the model.
type SnapshotMsg table.Snapshot

// Deps are the model's connections to the outside. Any of them may be nil.
type Deps struct {
	// Version is shown on the help screen.
	Version string
	// SetFocus names the container whose processes snapshots should
	// carry, or "" for none.
	SetFocus func(containerID string)
	// SetThreads says whether the processes should come with their
	// threads.
	SetThreads func(on bool)
	// SetNetworkFocus names the network whose containers' traffic
	// snapshots should carry, or "" for none.
	SetNetworkFocus func(networkID string)
	// InspectRaw fetches the daemon's inspect document of an object.
	InspectRaw func(kind docker.Kind, id string) ([]byte, error)
	// RefreshVolumeSizes starts a background computation of volume sizes.
	RefreshVolumeSizes func()
	// Logs passes the last lines of a container's log and then new ones to
	// emit until ctx or the log ends.
	Logs func(ctx context.Context, id string, opts docker.LogOptions, emit func(docker.LogLine)) error
}

// screen is one full-screen view.
type screen interface {
	// refresh recomputes the screen from the model and its own settings.
	refresh(m *Model)
	// key handles one key press and says whether it used it.
	key(m *Model, msg tea.KeyMsg) (bool, tea.Cmd)
	// capturing reports that the screen is taking text input: no key is a
	// global command then.
	capturing() bool
	// title is the first line of the screen, header the column titles
	// ("" for none), help the key hints in the last line.
	title(m *Model) string
	header(m *Model) string
	help(m *Model) string
	// lines returns up to height body lines, each at most m.width cells
	// wide, already styled.
	lines(m *Model, height int) []string
}

// messageHandler is implemented by screens that wait for asynchronous
// results.
type messageHandler interface {
	message(m *Model, msg tea.Msg)
}

// deselecter is implemented by lists whose cursor esc hides when there is
// nothing to go back to.
type deselecter interface {
	deselect(m *Model)
}

// sorted is implemented by screens whose rows are ordered by a column, which
// the header marks.
type sorted interface {
	// sortColumn returns the screen's fitted columns, the title of the
	// one rows are ordered by, and "↑" or "↓" for the direction.
	sortColumn() (cols []table.Col, title, arrow string)
	// sortBy orders rows by the column called title, or reverses the
	// order if they are already; false if that column does not sort.
	sortBy(title string) bool
}

// closer is implemented by screens that must clean up when popped.
type closer interface {
	close(m *Model)
}

var (
	styleHeader   = lipgloss.NewStyle().Bold(true).Reverse(true)
	styleSelected = lipgloss.NewStyle().Reverse(true)
	// styleActive marks what is currently chosen: the view in the title
	// and the column rows are ordered by in the header.
	// Not bold: many terminals draw bold black as dark grey.
	styleActive = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("6"))
	// styleTab marks the other views in the title, and the gaps between
	// the views.
	styleTab = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("7"))
	styles   = map[table.Style]lipgloss.Style{
		table.Dim:  lipgloss.NewStyle().Faint(true),
		table.Bold: lipgloss.NewStyle().Bold(true),
		table.Good: lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
		table.Warn: lipgloss.NewStyle().Foreground(lipgloss.Color("3")),
		table.Bad:  lipgloss.NewStyle().Foreground(lipgloss.Color("1")),

		table.Hue:     lipgloss.NewStyle().Foreground(lipgloss.Color("6")),
		table.Hue + 1: lipgloss.NewStyle().Foreground(lipgloss.Color("2")),
		table.Hue + 2: lipgloss.NewStyle().Foreground(lipgloss.Color("5")),
		table.Hue + 3: lipgloss.NewStyle().Foreground(lipgloss.Color("4")),
		table.Hue + 4: lipgloss.NewStyle().Foreground(lipgloss.Color("14")),
		table.Hue + 5: lipgloss.NewStyle().Foreground(lipgloss.Color("10")),
		table.Hue + 6: lipgloss.NewStyle().Foreground(lipgloss.Color("13")),
		table.Hue + 7: lipgloss.NewStyle().Foreground(lipgloss.Color("12")),

		styleMatch: lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("3")),
	}
)

// styleMatch marks search matches, in addition to the styles of table.
const styleMatch = table.Hue + table.NumHues

func styled(st table.Style, s string) string { return styles[st].Render(s) }

// view identifies a top-level list.
type view int

const (
	viewContainers view = iota
	viewNetworks
	viewVolumes
	viewImages
	numViews
)

var viewNames = [numViews]string{"containers", "networks", "volumes", "images"}

// Model is the bubbletea model.
type Model struct {
	deps Deps
	snap table.Snapshot

	width, height int

	current view
	bases   [numViews]screen
	stack   []screen

	lastClick    click
	networkFocus string // last passed to deps.SetNetworkFocus

	showEvents bool
	recentIDs  map[string]bool // containers with a recent event

	// totals selects rates or totals in every view.
	totals  table.Totals
	threads bool // the process view lists threads

	pending []tea.Cmd // issued during the current Update
}

// New returns a model whose container list starts with opts.
func New(opts table.Options, deps Deps) Model {
	m := Model{deps: deps, width: 120, height: 30}
	m.bases[viewContainers] = newContainers(opts)
	m.bases[viewNetworks] = newNetworks()
	m.bases[viewVolumes] = newVolumes()
	m.bases[viewImages] = newImages()
	return m
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return nil }

// top returns the screen in front.
func (m *Model) top() screen {
	if n := len(m.stack); n > 0 {
		return m.stack[n-1]
	}
	return m.bases[m.current]
}

// push puts s in front.
func (m *Model) push(s screen) {
	m.stack = append(m.stack, s)
	s.refresh(m)
}

// pop removes the screen in front; the bottom one stays.
func (m *Model) pop() {
	if m.drop() {
		m.top().refresh(m)
	}
}

// drop closes the top pushed screen without refreshing the one below.
func (m *Model) drop() bool {
	n := len(m.stack)
	if n == 0 {
		return false
	}
	if c, ok := m.stack[n-1].(closer); ok {
		c.close(m)
	}
	m.stack = m.stack[:n-1]
	return true
}

// show switches to a top-level list, leaving whatever was drilled into.
func (m *Model) show(v view) {
	for m.drop() {
	}
	m.current = v
	if v == viewVolumes && m.deps.RefreshVolumeSizes != nil {
		m.deps.RefreshVolumeSizes()
	}
	m.top().refresh(m)
}

// issue has the current Update return cmd, for screen methods that cannot
// return one themselves.
func (m *Model) issue(cmd tea.Cmd) { m.pending = append(m.pending, cmd) }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.update(msg)
	cmds := append(m.pending, cmd)
	m.pending = nil
	return m, tea.Batch(cmds...)
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.top().refresh(m)
	case tea.MouseMsg:
		return m.mouse(msg)
	case SnapshotMsg:
		m.snap = table.Snapshot(msg)
		m.observe()
		if m.totals.Mode == table.SinceSwitch {
			m.totals.Base.Observe(&m.snap)
		}
		// The container table records history from every snapshot.
		if c := m.bases[viewContainers]; c != m.top() {
			c.refresh(m)
		}
		m.top().refresh(m)
	case tea.KeyMsg:
		// Keys typed or pasted quickly arrive as one message. An earlier
		// one may change what a later one means, such as "/" before text.
		if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Alt {
			for _, r := range msg.Runes {
				m.issue(m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}))
			}
			return nil
		}
		return m.key(msg)
	default:
		for _, s := range m.stack {
			if h, ok := s.(messageHandler); ok {
				h.message(m, msg)
			}
		}
	}
	return nil
}

func (m *Model) key(msg tea.KeyMsg) tea.Cmd {
	top := m.top()
	if used, cmd := top.key(m, msg); used || top.capturing() {
		return cmd
	}
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "q":
		if len(m.stack) == 0 {
			return tea.Quit
		}
		m.pop()
	case "esc", "backspace", "left", "h":
		if d, ok := top.(deselecter); ok && len(m.stack) == 0 && msg.Type == tea.KeyEsc {
			d.deselect(m)
		}
		m.pop()
	case "1", "2", "3", "4":
		m.show(view(msg.Runes[0] - '1'))
	case "tab":
		m.show((m.current + 1) % numViews)
	case "shift+tab":
		m.show((m.current + numViews - 1) % numViews)
	case "e":
		m.showEvents = !m.showEvents
		m.top().refresh(m)
	case "a":
		m.cycleTotals()
	case "?":
		if _, open := top.(*help); !open {
			m.push(&help{})
		}
	}
	return nil
}

// cycleTotals switches to the next of rates and the totals modes; entering
// SinceSwitch takes a new baseline.
func (m *Model) cycleTotals() {
	m.totals.Mode = m.totals.Mode.Next()
	m.totals.Base = nil
	if m.totals.Mode == table.SinceSwitch {
		m.totals.Base = table.NewBaseline()
		m.totals.Base.Observe(&m.snap)
	}
	if c := m.bases[viewContainers]; c != m.top() {
		c.refresh(m)
	}
	m.top().refresh(m)
}

// totalsNote is the title's note of a totals mode, "" in rates.
func (m *Model) totalsNote() string {
	if n := m.totals.Note(); n != "" {
		return "  " + n
	}
	return ""
}

// eventLines is the height of the event pane including its header.
func (m *Model) eventLines() int {
	if !m.showEvents {
		return 0
	}
	n := min(max(m.height/3, 4), m.height-6)
	if n < 2 {
		return 0 // no room for the header and at least one event
	}
	return n
}

// bodyHeight is the number of lines left for a screen's body.
func (m *Model) bodyHeight() int {
	h := m.height - 2 - m.eventLines()
	if m.top().header(m) != "" {
		h--
	}
	if m.snap.Err != nil {
		h--
	}
	return max(h, 1)
}

// View implements tea.Model.
func (m Model) View() string {
	top := m.top()
	var b strings.Builder
	var marks []titleMark
	if k, ok := top.(marked); ok {
		marks = k.marks(&m)
	}
	b.WriteString(m.titleLine(top.title(&m), marks))
	b.WriteByte('\n')
	if m.snap.Err != nil {
		b.WriteString(styled(table.Bad, m.fit(table.Clean(fmt.Sprintf("docker: %v (retrying)", m.snap.Err)))))
		b.WriteByte('\n')
	}
	if h := top.header(&m); h != "" {
		if s, ok := top.(sorted); ok {
			left, right := 0, 0
			if sc, ok := top.(scroller); ok {
				left, right = sc.hidden()
			}
			cols, title, arrow := s.sortColumn()
			b.WriteString(m.sortedHeader(cols, title, arrow, left > 0, right > 0))
		} else {
			b.WriteString(styleHeader.Render(m.fit(h)))
		}
		b.WriteByte('\n')
	}
	body := m.bodyHeight()
	lines := top.lines(&m, body)
	for i := range body {
		if i < len(lines) {
			b.WriteString(lines[i])
		}
		b.WriteByte('\n')
	}
	for _, line := range m.eventPane() {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString(m.hints(top.help(&m)))
	return b.String()
}

// titleLine renders a screen's title, setting the current view's tab apart.
func (m *Model) titleLine(title string, marks []titleMark) string {
	title = table.Pad(title, m.titleRoom(), false) + m.limited()
	tabs := ""
	for _, short := range []bool{false, true} {
		if t := m.tabs(short); strings.Contains(title, t) {
			parts := m.tabParts(short)
			for v := range parts {
				if view(v) == m.current {
					parts[v] = styleActive.Render(parts[v])
				} else {
					parts[v] = styleTab.Render(parts[v])
				}
			}
			title, tabs = strings.Replace(title, t, tabMark, 1), strings.Join(parts, styleTab.Render(" "))
			break
		}
	}
	// The marks follow names, which could contain their text.
	for _, k := range append(m.marks(), marks...) {
		if i := strings.LastIndex(title, k.text); k.text != "" && i >= 0 {
			title = title[:i] + styled(k.style, k.text) + title[i+len(k.text):]
		}
	}
	return strings.Replace(title, tabMark, tabs, 1)
}

// tabMark stands for the tabs while the rest of a title is styled.
const tabMark = "\x00"

// titleMark is a part of a title to set apart.
type titleMark struct {
	text  string
	style table.Style
}

// marked is implemented by screens with marks of their own in the title.
type marked interface {
	marks(m *Model) []titleMark
}

// marks are the parts to set apart in any title: the host's usage,
// coloured like the limit bars, and the note on unreadable values.
func (m *Model) marks() []titleMark {
	var out []titleMark
	for _, u := range batch.HostUsage(m.snap) {
		out = append(out, titleMark{u.Text, table.Level(u.Frac)})
	}
	if note := strings.TrimSpace(m.limited()); note != "" {
		out = append(out, titleMark{note, table.Bad})
	}
	return out
}

// tabName names a top-level list as it appears in titles. The current one is
// bracketed, to stand out without colour too.
func tabName(v view, current bool) string {
	if current {
		return fmt.Sprintf("[%d %s]", v+1, viewNames[v])
	}
	return fmt.Sprintf("%d %s", v+1, viewNames[v])
}

// limited is the note at the right end of the title that values are
// missing for lack of permission, with the gap in front of it; "" if none
// are, or the screen shows no such values.
func (m *Model) limited() string {
	switch m.top().(type) {
	case *containers, *procs:
	default:
		return ""
	}
	switch {
	case !m.snap.Denied():
		return ""
	case os.Geteuid() != 0:
		return "  limited data (not root)"
	}
	return "  limited data (permissions)"
}

// titleRoom is the width left for the title in front of the note.
func (m *Model) titleRoom() int {
	return max(m.width-runewidth.StringWidth(m.limited()), 0)
}

// tabs names the top-level lists, for titles; short gives the other lists
// by number only.
func (m *Model) tabs(short bool) string { return strings.Join(m.tabParts(short), " ") }

func (m *Model) tabParts(short bool) []string {
	parts := make([]string, numViews)
	for v := range numViews {
		parts[v] = tabName(v, v == m.current)
		if short && v != m.current {
			parts[v] = strconv.Itoa(int(v) + 1)
		}
	}
	return parts
}

// withTabs returns title(tabs) with the long tabs if that fits the screen.
func (m *Model) withTabs(title func(tabs string) string) string {
	if t := title(m.tabs(false)); runewidth.StringWidth(t) <= m.titleRoom() {
		return t
	}
	return title(m.tabs(true))
}

// sortedHeader renders column titles with the sort column set apart by
// colour and an arrow for the direction.
//
// left and right say that columns are hidden on that side: the first column
// then ends in ‹ and ›.
func (m *Model) sortedHeader(cols []table.Col, title, arrow string, left, right bool) string {
	var b strings.Builder
	used := 0
	for i, c := range cols {
		if c.Width == 0 {
			continue
		}
		if used > 0 {
			b.WriteString(styleHeader.Render(" "))
			used++
		}
		switch {
		case i == 0 && (left || right) && c.Width >= 4:
			name, style := c.Title, styleHeader
			if c.Title == title {
				name, style = c.Title+arrow, styleActive
			}
			marks := []rune("  ")
			if left {
				marks[0] = '‹'
			}
			if right {
				marks[1] = '›'
			}
			b.WriteString(style.Render(table.Pad(name, c.Width-2, false)) + styleHeader.Render(string(marks)))
		case c.Title == title:
			b.WriteString(styleActive.Render(table.Pad(c.Title+arrow, c.Width, c.Right)))
		default:
			b.WriteString(styleHeader.Render(table.Pad(c.Title, c.Width, c.Right)))
		}
		used += c.Width
	}
	if used < m.width {
		b.WriteString(styleHeader.Render(strings.Repeat(" ", m.width-used)))
	}
	return b.String()
}

// hints renders the key hints of the last line with dimmed descriptions.
// Items are separated by two spaces, and each starts with its key.
func (m *Model) hints(line string) string {
	items := strings.Split(m.fit(line), "  ")
	for i, item := range items {
		key, desc, found := strings.Cut(item, " ")
		if found {
			desc = " " + desc
		}
		items[i] = key + styled(table.Dim, desc)
	}
	return strings.Join(items, styled(table.Dim, "  "))
}

// fit cuts or pads a plain line to the screen width.
func (m *Model) fit(s string) string { return table.Pad(s, m.width, false) }

// row renders one table row. The selected one is drawn in a single style:
// colours inside a reversed line are unreadable on many terminals.
func (m *Model) row(cols []table.Col, cells []table.Cell, base table.Style, selected bool) string {
	if selected {
		return styleSelected.Render(m.fit(table.Line(cols, cells, table.Plain, nil)))
	}
	return table.Line(cols, cells, base, styled)
}

// list is the cursor of a scrolling list. It starts out hidden, with no row
// selected. While shown it follows its row by key when rows are re-sorted.
type list struct {
	shown  bool
	key    string
	cursor int
	offset int
	keys   []string
}

// sync adopts the new row keys and keeps the cursor visible in height lines.
func (l *list) sync(keys []string, height int) {
	l.keys = keys
	if i := slices.Index(keys, l.key); i >= 0 {
		l.cursor = i
	} else {
		// The row under the cursor is gone; stay at the same position.
		l.cursor = min(l.cursor, max(len(keys)-1, 0))
		if len(keys) > 0 && l.shown {
			l.key = keys[l.cursor]
		}
	}
	if l.cursor < l.offset {
		l.offset = l.cursor
	}
	if l.cursor >= l.offset+height {
		l.offset = l.cursor - height + 1
	}
	l.offset = max(min(l.offset, len(keys)-height), 0)
}

// move shifts the cursor by delta rows. A hidden cursor counts as sitting
// just above the first visible row, and moving up from the first row hides
// it.
func (l *list) move(delta int) {
	if len(l.keys) == 0 {
		return
	}
	switch {
	case !l.shown && delta <= 0:
		return
	case !l.shown:
		l.shown = true
		l.cursor = min(l.offset+delta-1, len(l.keys)-1)
	case l.cursor == 0 && delta < 0:
		l.hide()
		return
	default:
		l.cursor = min(max(l.cursor+delta, 0), len(l.keys)-1)
	}
	l.key = l.keys[l.cursor]
}

// hide removes the cursor and scrolls back to the top.
func (l *list) hide() {
	l.shown, l.key, l.cursor, l.offset = false, "", 0, 0
}

// is reports whether row i is under the cursor.
func (l *list) is(i int) bool { return l.shown && i == l.cursor }

// index returns the row under the cursor, or -1 when it is hidden or the
// list is empty.
func (l *list) index() int {
	if !l.shown || l.cursor >= len(l.keys) {
		return -1
	}
	return l.cursor
}

// follow puts the cursor on the row with the given key at the next sync.
func (l *list) follow(key string) { l.shown, l.key = true, key }

// navigate handles the movement keys shared by all lists.
func (l *list) navigate(msg tea.KeyMsg, page int) bool {
	switch msg.String() {
	case "up", "k":
		l.move(-1)
	case "down", "j":
		l.move(1)
	case "pgup":
		l.move(-page)
	case "pgdown":
		l.move(page)
	case "home", "g":
		if l.shown {
			l.cursor = 0
			l.move(0)
		}
	case "end", "G":
		l.move(len(l.keys))
	default:
		return false
	}
	return true
}

// filter is a one-line text input for filtering a list.
type filter struct {
	text   string
	typing bool
	before string // text when typing began, restored by esc
}

// open starts typing.
func (f *filter) open() { f.typing, f.before = true, f.text }

// key handles a key press and says whether it used it: all while typing, "/"
// and esc otherwise.
func (f *filter) key(msg tea.KeyMsg) bool {
	if !f.typing {
		switch {
		case msg.String() == "/":
			f.open()
		case msg.Type == tea.KeyEsc && f.text != "":
			f.text = ""
		default:
			return false
		}
		return true
	}
	switch msg.Type {
	case tea.KeyEnter:
		f.typing = false
	case tea.KeyEsc, tea.KeyCtrlC:
		f.typing = false
		f.text = f.before
	case tea.KeyCtrlU:
		f.text = ""
	case tea.KeyBackspace:
		if r := []rune(f.text); len(r) > 0 {
			f.text = string(r[:len(r)-1])
		}
	case tea.KeyRunes, tea.KeySpace:
		f.text += string(msg.Runes)
	}
	return true
}

// prompt is the input line while typing.
func (f *filter) prompt(name string) string {
	return name + ": " + f.text + "█   (enter keep, ctrl+u clear, esc cancel)"
}

// help prefixes the key hints with the filter's state.
func (f *filter) help(hints string) string {
	switch {
	case f.typing:
		return f.prompt("filter")
	case f.text != "":
		return "filter: " + f.text + " (esc clears)   " + hints
	}
	return hints
}
