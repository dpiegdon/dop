package ui

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

const (
	logTail     = 200  // lines requested from before the screen was opened
	logCapacity = 5000 // lines kept
	logBatch    = 500  // lines per message
)

// logs shows the end of a container's log and follows it.
type logs struct {
	id     string
	name   string
	cancel context.CancelFunc // nil until the stream is started
	stream logStream

	buf    []logRow // oldest first
	next   int      // seq of the next line
	end    *logRow  // the closing line, nil while the stream is open
	rows   []logRow // buf filtered, then end
	cols   []table.Col
	list   list
	filter filter
	// follow keeps the newest line in view; the cursor is hidden then.
	follow bool
}

type logRow struct {
	seq   int // increases from row to row
	text  string
	style table.Style
}

// logStream passes lines from the client to the screen.
type logStream struct {
	lines chan docker.LogLine
	err   error // valid once lines is closed
}

// logMsg carries new lines to one log screen.
type logMsg struct {
	view  *logs
	lines []docker.LogLine
	ended bool
	err   error
}

func newLogs(containerID string) screen {
	return &logs{id: containerID, name: table.ShortID(containerID), follow: true}
}

// start opens the stream.
func (s *logs) start(m *Model) {
	var ctx context.Context
	ctx, s.cancel = context.WithCancel(context.Background())
	tty := false
	for _, e := range m.snap.Entries {
		if e.C.ID == s.id {
			s.name, tty = e.C.Name, e.C.TTY
		}
	}
	fetch := m.deps.Logs
	if fetch == nil {
		return
	}
	s.stream.lines = make(chan docker.LogLine, logBatch)
	m.issue(func() tea.Msg {
		s.stream.err = fetch(ctx, s.id, logTail, tty, func(l docker.LogLine) {
			select {
			case s.stream.lines <- l:
			case <-ctx.Done():
			}
		})
		close(s.stream.lines)
		return nil
	})
	m.issue(s.wait)
}

// wait is the command that returns the next lines as a logMsg.
func (s *logs) wait() tea.Msg {
	msg := logMsg{view: s}
	line, ok := <-s.stream.lines
	for ok {
		msg.lines = append(msg.lines, line)
		if len(msg.lines) == logBatch {
			return msg
		}
		select {
		case line, ok = <-s.stream.lines:
		default:
			return msg
		}
	}
	msg.ended, msg.err = true, s.stream.err
	return msg
}

func (s *logs) message(m *Model, msg tea.Msg) {
	res, ok := msg.(logMsg)
	if !ok || res.view != s {
		return
	}
	for _, l := range res.lines {
		row := logRow{seq: s.next, text: table.Clean(stripEscapes(l.Text))}
		if l.Stderr {
			row.style = table.Warn
		}
		s.buf = append(s.buf, row)
		s.next++
	}
	s.buf = s.buf[max(len(s.buf)-logCapacity, 0):]
	switch {
	case !res.ended:
		m.issue(s.wait)
	case res.err != nil:
		s.end = &logRow{seq: math.MaxInt, text: table.Clean("error: " + res.err.Error()), style: table.Bad}
	default:
		s.end = &logRow{seq: math.MaxInt, text: "— log stream ended —", style: table.Dim}
	}
	s.refresh(m)
}

func (s *logs) close(*Model) {
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *logs) refresh(m *Model) {
	if s.cancel == nil {
		s.start(m)
	}
	top := 0 // seq of the first visible row
	if s.list.offset < len(s.rows) {
		top = s.rows[s.list.offset].seq
	}

	s.rows = nil
	needle := strings.ToLower(s.filter.text)
	for _, r := range s.buf {
		if needle == "" || strings.Contains(strings.ToLower(r.text), needle) {
			s.rows = append(s.rows, r)
		}
	}
	if s.end != nil {
		s.rows = append(s.rows, *s.end)
	}
	s.cols = lineCols(m.width)
	keys := make([]string, len(s.rows))
	for i := range s.rows {
		keys[i] = strconv.Itoa(s.rows[i].seq)
	}

	height := m.bodyHeight()
	offset := sort.Search(len(s.rows), func(i int) bool { return s.rows[i].seq >= top })
	s.list.offset = offset
	s.list.sync(keys, height)
	if !s.list.shown {
		// sync scrolls to the top when the cursor is hidden.
		bottom := max(len(s.rows)-height, 0)
		if s.follow {
			offset = bottom
		}
		s.list.offset = min(offset, bottom)
	}
}

func (s *logs) capturing() bool { return s.filter.typing }

func (s *logs) key(m *Model, msg tea.KeyMsg) (bool, tea.Cmd) {
	if !s.filter.key(msg) {
		switch msg.String() {
		case "f":
			s.follow = !s.follow
			if s.follow {
				s.list.hide()
			}
		case "G", "end":
			s.follow = true
			s.list.hide()
		default:
			s.enter(msg, m.bodyHeight())
			if !s.list.navigate(msg, m.bodyHeight()) {
				return false, nil
			}
			s.follow = false
		}
	}
	s.refresh(m)
	return true, nil
}

// enter prepares a hidden cursor for a key that moves up, which the list
// ignores: up starts below the last visible row, pgup on the first one, and
// home scrolls to the top.
func (s *logs) enter(msg tea.KeyMsg, height int) {
	if s.list.shown || len(s.rows) == 0 {
		return
	}
	switch msg.String() {
	case "up", "k":
		s.list.shown = true
		s.list.cursor = min(s.list.offset+height, len(s.rows))
	case "pgup":
		s.list.shown = true
		s.list.cursor = s.list.offset
	case "home", "g":
		s.list.offset = 0
	}
}

func (s *logs) title(*Model) string {
	state := "paused"
	if s.follow {
		state = "following"
	}
	count := fmt.Sprintf("%d lines", len(s.buf))
	if s.filter.text != "" {
		shown := len(s.rows)
		if s.end != nil {
			shown--
		}
		count = fmt.Sprintf("%d of %s", shown, count)
	}
	return fmt.Sprintf("dop  %s  logs  %s  %s", table.Clean(s.name), state, count)
}

func (s *logs) header(*Model) string { return "" }

func (s *logs) help(*Model) string {
	return s.filter.help("↑↓ move  f follow/pause  G newest  / filter  esc back  q quit")
}

func (s *logs) lines(m *Model, height int) []string {
	if len(s.rows) == 0 {
		notice := "no log output yet"
		if len(s.buf) > 0 {
			notice = "no matching lines"
		}
		return []string{styled(table.Dim, m.fit(notice))}
	}
	var out []string
	for i := s.list.offset; i < len(s.rows) && len(out) < height; i++ {
		r := s.rows[i]
		out = append(out, m.row(s.cols, []table.Cell{table.Text(r.text)}, r.style, s.list.is(i)))
	}
	return out
}

// stripEscapes removes ANSI escape sequences from s and expands tabs to
// four spaces.
func stripEscapes(s string) string {
	s = strings.ReplaceAll(s, "\t", "    ")
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var b strings.Builder
	for {
		before, rest, found := strings.Cut(s, "\x1b")
		b.WriteString(before)
		if !found {
			return b.String()
		}
		s = rest[escapeLen(rest):]
	}
}

// escapeLen returns the length of the escape sequence whose ESC precedes s.
func escapeLen(s string) int {
	if s == "" {
		return 0
	}
	i := 0
	switch s[0] {
	case '[': // CSI: parameters, then a final byte
		i = 1
		for i < len(s) && s[i] >= 0x20 && s[i] < 0x40 {
			i++
		}
	case ']', 'P', 'X', '^', '_': // OSC and other strings: up to BEL or ESC \
		for i = 1; i < len(s); i++ {
			if s[i] == '\a' {
				return i + 1
			}
			if s[i] == 0x1b {
				if strings.HasPrefix(s[i:], "\x1b\\") {
					return i + 2
				}
				return i
			}
		}
		return i
	default: // intermediate bytes, then a final byte
		for i < len(s) && s[i] >= 0x20 && s[i] < 0x30 {
			i++
		}
	}
	if i < len(s) && s[i] >= 0x30 && s[i] < 0x7f {
		i++
	}
	return i
}
