package ui

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

const (
	logTail      = 200  // lines requested from before the screen was opened
	logTailMin   = 20   // the least of them per container of a group
	logCapacity  = 5000 // lines kept
	logBatch     = 500  // lines per message
	logNameWidth = 24   // widest container name in front of lines
)

// logs shows the end of the logs of one or several containers and follows
// them.
type logs struct {
	// group is the key of the table group whose containers are followed,
	// "" for a single container.
	group   string
	members []*logMember
	// started holds when each container of the group known so far was
	// started; a later start makes it join.
	started map[string]time.Time

	ctx    context.Context
	cancel context.CancelFunc // nil until the streams are started
	items  chan logItem       // from all streams

	buf    []logRow // oldest first
	next   int      // seq of the next line
	end    *logRow  // the closing line, nil while a stream is open
	rows   []logRow // buf filtered, then end
	cols   []table.Col
	list   list
	filter filter
	// follow keeps the newest line in view; the cursor is hidden then.
	follow bool
}

// logMember is a container whose log is shown.
type logMember struct {
	id    string
	name  string
	style table.Style // of the name in front of lines
	open  bool        // its stream has not ended
}

type logRow struct {
	seq    int        // unique, in order of arrival
	member *logMember // nil for the closing line
	time   time.Time  // zero if not known
	text   string
	style  table.Style
}

// logItem is a line of a member's log, or the end of its stream.
type logItem struct {
	member *logMember
	line   docker.LogLine
	ended  bool
	err    error // why the stream ended
}

// logMsg carries new items to one log screen.
type logMsg struct {
	view  *logs
	items []logItem
}

func newLogs(containerID string) screen {
	s := &logs{follow: true}
	s.add(containerID)
	return s
}

// newGroupLogs shows the logs of the given containers of a table group, and
// of those of its containers that start later.
func newGroupLogs(group string, containerIDs []string) screen {
	s := &logs{group: group, started: map[string]time.Time{}, follow: true}
	for _, id := range containerIDs {
		s.add(id)
	}
	return s
}

// add makes a container a member without opening its stream.
func (s *logs) add(id string) *logMember {
	c := &logMember{id: id, name: table.ShortID(id), style: table.Hue + table.Style(len(s.members)%table.NumHues)}
	s.members = append(s.members, c)
	return c
}

// inGroup reports whether c belongs to the project, service or standalone
// group with the given key.
func inGroup(c *docker.Container, key string) bool {
	if c.Project() == "" {
		return key == table.StandaloneKey
	}
	return key == c.Project() || c.Service() != "" && key == table.ServiceKey(c.Project(), c.Service())
}

// start opens the streams of the initial members.
func (s *logs) start(m *Model) {
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.items = make(chan logItem, logBatch)
	tail := logTail
	if n := len(s.members); n > 1 {
		tail = max(logTail/n, logTailMin)
	}
	for _, c := range s.members {
		s.stream(m, c, tail)
	}
	if s.group != "" {
		for _, e := range m.snap.Entries {
			if inGroup(e.C, s.group) {
				s.started[e.C.ID] = e.C.StartedAt
			}
		}
	}
	m.issue(s.wait)
}

// join opens streams for containers of the group started since the last call.
func (s *logs) join(m *Model) {
	if s.group == "" {
		return
	}
	for _, e := range m.snap.Entries {
		if !e.C.Running() || !inGroup(e.C, s.group) {
			continue
		}
		if at, ok := s.started[e.C.ID]; ok && !e.C.StartedAt.After(at) {
			continue
		}
		var c *logMember
		if i := slices.IndexFunc(s.members, func(c *logMember) bool { return c.id == e.C.ID }); i >= 0 {
			c = s.members[i]
		} else {
			c = s.add(e.C.ID)
		}
		if c.open {
			continue // the stream of its previous run is about to end
		}
		s.started[e.C.ID] = e.C.StartedAt
		s.stream(m, c, 0)
		s.end = nil
	}
}

// stream starts passing a member's log to s.items.
func (s *logs) stream(m *Model, c *logMember, tail int) {
	opts := docker.LogOptions{Tail: tail, Timestamps: s.group != ""}
	for _, e := range m.snap.Entries {
		if e.C.ID == c.id {
			c.name, opts.TTY = table.Clean(e.C.Name), e.C.TTY
		}
	}
	fetch := m.deps.Logs
	if fetch == nil {
		return
	}
	c.open = true
	ctx, cancel := context.WithCancel(s.ctx)
	send := func(it logItem) {
		select {
		case s.items <- it:
		case <-ctx.Done():
		}
	}
	m.issue(func() tea.Msg {
		defer cancel()
		err := fetch(ctx, c.id, opts, func(l docker.LogLine) { send(logItem{member: c, line: l}) })
		send(logItem{member: c, ended: true, err: err})
		return nil
	})
}

// wait is the command that returns the next items as a logMsg.
func (s *logs) wait() tea.Msg {
	msg := logMsg{view: s}
	select {
	case it := <-s.items:
		msg.items = append(msg.items, it)
	case <-s.ctx.Done():
		return nil
	}
	for len(msg.items) < logBatch {
		select {
		case it := <-s.items:
			msg.items = append(msg.items, it)
		default:
			return msg
		}
	}
	return msg
}

func (s *logs) message(m *Model, msg tea.Msg) {
	res, ok := msg.(logMsg)
	if !ok || res.view != s {
		return
	}
	for _, it := range res.items {
		if it.ended {
			s.ended(it)
			continue
		}
		row := logRow{member: it.member, time: it.line.Time, text: table.Clean(stripEscapes(it.line.Text))}
		if it.line.Stderr {
			row.style = table.Warn
		}
		s.insert(row)
	}
	s.buf = s.buf[max(len(s.buf)-logCapacity, 0):]
	m.issue(s.wait)
	s.refresh(m)
}

// ended notes the end of a member's stream.
func (s *logs) ended(it logItem) {
	it.member.open = false
	if it.err != nil {
		row := logRow{member: it.member, text: table.Clean("error: " + it.err.Error()), style: table.Bad}
		if s.group == "" {
			row.seq, row.member = math.MaxInt, nil
			s.end = &row
			return
		}
		s.insert(row)
	}
	if !slices.ContainsFunc(s.members, func(c *logMember) bool { return c.open }) {
		s.end = &logRow{seq: math.MaxInt, text: "— log stream ended —", style: table.Dim}
	}
}

// insert adds a row to buf: before the later ones at its end, or last if its
// time is not known.
func (s *logs) insert(row logRow) {
	row.seq = s.next
	s.next++
	at := len(s.buf)
	if !row.time.IsZero() {
		for i := len(s.buf) - 1; i >= 0; i-- {
			t := s.buf[i].time
			if t.After(row.time) {
				at = i
			} else if !t.IsZero() {
				break
			}
		}
	}
	s.buf = slices.Insert(s.buf, at, row)
}

func (s *logs) close(*Model) {
	if s.cancel != nil {
		s.cancel()
	}
}

// prefixed reports whether lines start with the container name.
func (s *logs) prefixed() bool { return len(s.members) > 1 }

// layout returns the columns of a line.
func (s *logs) layout(width int) []table.Col {
	cols := lineCols(width)
	if !s.prefixed() {
		return cols
	}
	names := 0
	for _, c := range s.members {
		names = max(names, runewidth.StringWidth(c.name))
	}
	names = min(names, logNameWidth)
	return table.Fit([]table.Col{{Width: names + len(" |"), Prio: 1}, {Width: 10, Flex: true}}, width)
}

// cells returns the cells of a line for the columns s.cols.
func (s *logs) cells(r logRow) []table.Cell {
	text := table.Text(r.text)
	if !s.prefixed() {
		return []table.Cell{text}
	}
	name := table.Pad(r.member.name, s.cols[0].Width-len(" |"), false)
	return []table.Cell{table.Styled(name+" |", r.member.style), text}
}

// matches reports whether a line contains needle, which is in lower case.
func (s *logs) matches(r logRow, needle string) bool {
	return strings.Contains(strings.ToLower(r.text), needle) ||
		s.prefixed() && strings.Contains(strings.ToLower(r.member.name), needle)
}

func (s *logs) refresh(m *Model) {
	if s.cancel == nil {
		s.start(m)
	} else {
		s.join(m)
	}
	top := -1 // seq of the first visible row
	if s.list.offset < len(s.rows) {
		top = s.rows[s.list.offset].seq
	}

	s.rows = nil
	offset := 0 // of that row, or of the next one still shown
	needle := strings.ToLower(s.filter.text)
	for _, r := range s.buf {
		if r.seq == top {
			offset = len(s.rows)
		}
		if s.matches(r, needle) {
			s.rows = append(s.rows, r)
		}
	}
	if top == math.MaxInt {
		offset = len(s.rows)
	}
	if s.end != nil {
		s.rows = append(s.rows, *s.end)
	}
	s.cols = s.layout(m.width)
	keys := make([]string, len(s.rows))
	for i := range s.rows {
		keys[i] = strconv.Itoa(s.rows[i].seq)
	}

	height := m.bodyHeight()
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
	return fmt.Sprintf("dop  %s  %s  %s", s.subject(), state, count)
}

// subject says whose logs are shown.
func (s *logs) subject() string {
	if !s.prefixed() {
		return s.members[0].name + "  logs"
	}
	name := table.GroupName(s.group)
	if project, service, ok := strings.Cut(s.group, "\x00"); ok && project != "" {
		name = service
	}
	return fmt.Sprintf("%s  logs  (%d containers)", table.Clean(name), len(s.members))
}

func (s *logs) header(*Model) string { return "" }

func (s *logs) help(*Model) string {
	return s.filter.help("? help  ↑↓ move  f pause  G newest  / filter  q back")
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
		cols, cells := lineCols(m.width), []table.Cell{table.Text(r.text)}
		if r.member != nil {
			cols, cells = s.cols, s.cells(r)
		}
		out = append(out, m.row(cols, cells, r.style, s.list.is(i)))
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
