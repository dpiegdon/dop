package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/table"
)

// helpText lists every key. A line without a tab is a heading.
var helpText = []string{
	"Everywhere",
	"1 2 3 4\tcontainers, networks, volumes, images",
	"tab, shift+tab\tnext, previous view",
	"↓ ↑, j k\tmove the cursor; ↑ on the first row hides it",
	"PgDn PgUp, End Home, G g\tmove by page, to the last, to the first row",
	"/\tfilter the list; enter keeps it, esc clears it",
	"while typing\tctrl+u clears the text, esc cancels the change",
	"i\tdetails of the row; in the process view, of the container",
	"e\tevent pane on or off; in container details see there",
	"a\trates; totals since the switch; totals since start",
	"q\tback; quit from a top-level view",
	"esc, backspace, h\tback; in a top-level view esc hides the cursor",
	"← →\tin tables: scroll the columns after the first; else back, enter",
	"?\tthis help",
	"ctrl+c\tquit; while typing: cancel the input",
	"",
	"Mouse",
	"click\tput the cursor on a row; on a view in the title: switch to it",
	"click on ▼ ▶\tfold or unfold the group",
	"double click\tas enter",
	"right button\tback",
	"click on a column title\tsort by it; again: reverse the order",
	"click on the last line\tas the key of the hint",
	"wheel\tmove the cursor, text by 3 lines; on the title: next, previous view",
	"alt+wheel\tscroll the columns; also a sideways wheel",
	"",
	"Containers",
	"enter\tprocesses of the container; fold a group row",
	"l\tfollow the log of the container, or of all containers of the group row",
	"space\tfold the project or service at the cursor",
	"< >, , .\tprevious, next sort column",
	"r\treverse the sort order",
	"t, f\tproject tree or flat list",
	"o\trunning containers only",
	"c\tclear the ! marker at the cursor; everywhere when the cursor is hidden",
	"",
	"Processes",
	"< >, , .\tprevious, next sort column",
	"r\treverse the sort order",
	"t\tprocess tree (default) or flat list",
	"T\tthreads below their process, on or off",
	"l\tfollow the container's log",
	"",
	"Networks, volumes, images",
	"enter\tdetails of the row; fold a group row",
	"space\tfold the project at the cursor",
	"< >, , .\tprevious, next sort column",
	"r\treverse the sort order",
	"u\tunused volumes or images only",
	"",
	"Details",
	"enter, →\tfollow the link at the cursor (lines marked →)",
	"i\traw inspect JSON; again: back to the details",
	"/\tsearch, also in the JSON; n N: next, previous match",
	"e\tshow or mask environment values (containers)",
	"",
	"Limited",
	"?\ta value that could not be read for lack of permission",
	"≥\ta sum that leaves such values out",
	"\troot can read all: network and I/O counters, user names",
	"",
	"Logs",
	"/\tsearch: highlight matches and jump to the newest one above",
	"n N\tnext newer, older match",
	"&\tfilter lines, also by container name in a group log",
	"S\tall lines since the container's start, or the last lines",
	"esc\tclear the search, then the filter, then back",
	"f\tpause or resume following",
	"G, End\tjump to the newest line and follow",
}

var helpCols = []table.Col{{Width: 2}, {Width: 26}, {Width: 20, Flex: true}}

// help is the screen listing all keys.
type help struct {
	list list
}

func (s *help) refresh(m *Model) {
	s.list.sync(lineKeys(len(helpText)), m.bodyHeight())
}

func (s *help) key(m *Model, msg tea.KeyMsg) (bool, tea.Cmd) {
	if !s.list.navigate(msg, m.bodyHeight()) {
		return false, nil
	}
	s.refresh(m)
	return true, nil
}

func (s *help) capturing() bool { return false }

// title has the version at the right edge.
func (s *help) title(m *Model) string {
	const left = "dop  keys"
	version := m.deps.Version
	gap := m.width - runewidth.StringWidth(left) - runewidth.StringWidth(version)
	if version == "" || gap < 2 {
		return left
	}
	return left + strings.Repeat(" ", gap) + version
}
func (s *help) header(*Model) string { return "" }
func (s *help) help(*Model) string   { return "↑↓ scroll  q back" }

func (s *help) lines(m *Model, height int) []string {
	cols := table.Fit(helpCols, m.width)
	var out []string
	for i := s.list.offset; i < len(helpText) && len(out) < height; i++ {
		keys, action, ok := strings.Cut(helpText[i], "\t")
		if !ok {
			out = append(out, m.row(lineCols(m.width), []table.Cell{table.Styled(keys, table.Bold)}, table.Plain, s.list.is(i)))
			continue
		}
		cells := []table.Cell{nil, table.Text(keys), table.Text(action)}
		out = append(out, m.row(cols, cells, table.Plain, s.list.is(i)))
	}
	return out
}
