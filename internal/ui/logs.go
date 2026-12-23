package ui

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

const (
	logTail         = 200    // lines requested from before the screen was opened
	logTailMin      = 20     // the least of them per container of a group
	logCapacity     = 5000   // lines kept
	logBatch        = 500    // lines per message
	logFullCapacity = 200000 // logCapacity for the log since the start
	logFullBatch    = 5000   // logBatch for the log since the start
	logNameWidth    = 24     // widest container name in front of lines
)

// logs shows the end of the logs of one or several containers, or all since
// their last start, and follows them.
// logMaxBytes is how much text is kept, whatever the number of lines.
var logMaxBytes = 64 << 20

type logs struct {
	// group is the key of the table group whose containers are followed,
	// "" for a single container.
	group   string
	members []*logMember
	// started holds when each container of the group known so far was
	// started; a later start makes it join.
	started map[string]time.Time

	feed    *logFeed // nil until the streams are started
	full    bool     // the log since the start instead of its tail
	dropped bool     // lines were dropped since the streams were started

	// buf and rows are in the order of compareRows.
	buf   []*logRow
	bytes int       // length of the text in buf
	next  int       // seq of the next line
	end   *logRow   // the closing line, nil while a stream is open
	rows  []*logRow // buf filtered; end is shown below
	hits  int       // rows that match the search
	cols  []table.Col

	filter, search filter
	applied        logPatterns // what rows and hits were computed with
	stale          bool        // rows must be computed anew
	notice         string      // on the last key, "" for none

	// follow keeps the newest line in view; the cursor is hidden then.
	follow bool
	offset int // index of the first visible row
	cursor int // index of the row under the cursor, -1 when hidden
	// top and current are the rows at offset and cursor, to find them again
	// when the rows change.
	top, current *logRow
}

// logPatterns decide which lines are shown and which of them match.
type logPatterns struct {
	filter, search string // in lower case
	names          bool   // filter matches container names too
}

// logFeed carries the lines of all streams opened together.
type logFeed struct {
	ctx    context.Context
	cancel context.CancelFunc
	items  chan logItem
}

// logMember is a container whose log is shown.
type logMember struct {
	id    string
	name  string
	style table.Style // of the name in front of lines
	open  bool        // its stream has not ended
}

type logRow struct {
	seq    int        // unique, in order of arrival; -1 for the closing line
	member *logMember // nil for the closing line
	time   time.Time  // that of the line before if not known
	text   string
	style  table.Style
	hit    bool // matches the search; valid for shown rows
}

// compareRows orders rows by time, then by arrival.
func compareRows(a, b *logRow) int {
	return cmp.Or(a.time.Compare(b.time), cmp.Compare(a.seq, b.seq))
}

// findRow returns the index of r, or of the first later one.
func findRow(rows []*logRow, r *logRow) int {
	i, _ := slices.BinarySearchFunc(rows, r, compareRows)
	return i
}

// mergeRows adds the ordered rows of add to rows.
func mergeRows(rows, add []*logRow) []*logRow {
	if len(add) == 0 {
		return rows
	}
	at := findRow(rows, add[0])
	later := slices.Clone(rows[at:])
	rows = rows[:at]
	for len(later) > 0 && len(add) > 0 {
		from := &add
		if compareRows(later[0], add[0]) < 0 {
			from = &later
		}
		rows = append(rows, (*from)[0])
		*from = (*from)[1:]
	}
	return append(append(rows, later...), add...)
}

// dropRows removes the first n rows.
func dropRows(rows []*logRow, n int) []*logRow {
	clear(rows[:n]) // the array lives on
	return rows[n:]
}

// logItem is a line of a member's log, or the end of its stream.
type logItem struct {
	member *logMember
	line   docker.LogLine
	ended  bool
	err    error // why the stream ended
}

// logMsg carries new items of a feed.
type logMsg struct {
	feed  *logFeed
	items []logItem
}

func newLogs(containerID string) screen {
	s := &logs{follow: true, cursor: -1}
	s.addMember(containerID)
	return s
}

// newGroupLogs shows the logs of the given containers of a table group, and
// of those of its containers that start later.
func newGroupLogs(group string, containerIDs []string) screen {
	s := &logs{group: group, started: map[string]time.Time{}, follow: true, cursor: -1}
	for _, id := range containerIDs {
		s.addMember(id)
	}
	return s
}

// addMember makes a container a member without opening its stream.
func (s *logs) addMember(id string) *logMember {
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

// start opens the streams of the members.
func (s *logs) start(m *Model) {
	batch := logBatch
	if s.full {
		batch = logFullBatch
	}
	s.feed = &logFeed{items: make(chan logItem, batch)}
	s.feed.ctx, s.feed.cancel = context.WithCancel(context.Background())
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
	m.issue(s.feed.wait)
}

// toggleFull switches between the tail of the log and all of it since the
// start.
func (s *logs) toggleFull(m *Model) {
	s.close(m)
	s.full, s.dropped = !s.full, false
	s.buf, s.rows, s.hits, s.end, s.bytes = nil, nil, 0, nil, 0
	for _, c := range s.members {
		c.open = false
	}
	s.resume()
	s.start(m)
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
			c = s.addMember(e.C.ID)
		}
		if c.open {
			continue // the stream of its previous run is about to end
		}
		s.started[e.C.ID] = e.C.StartedAt
		s.stream(m, c, 0)
		s.end = nil
	}
}

// stream starts passing a member's log to s.feed: the last tail lines, or
// those since its start if s.full.
func (s *logs) stream(m *Model, c *logMember, tail int) {
	if s.full {
		tail = -1
	}
	s.stale = true // the name may change
	opts := docker.LogOptions{Tail: tail, Timestamps: s.group != ""}
	for _, e := range m.snap.Entries {
		if e.C.ID == c.id {
			c.name, opts.TTY = table.Clean(e.C.Name), e.C.TTY
			if s.full {
				opts.Since = e.C.StartedAt
			}
		}
	}
	fetch := m.deps.Logs
	if fetch == nil {
		return
	}
	c.open = true
	feed := s.feed
	ctx, cancel := context.WithCancel(feed.ctx)
	send := func(it logItem) {
		select {
		case feed.items <- it:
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
func (f *logFeed) wait() tea.Msg {
	msg := logMsg{feed: f}
	select {
	case it := <-f.items:
		msg.items = append(msg.items, it)
	case <-f.ctx.Done():
		return nil
	}
	for len(msg.items) < cap(f.items) {
		select {
		case it := <-f.items:
			msg.items = append(msg.items, it)
		default:
			return msg
		}
	}
	return msg
}

func (s *logs) message(m *Model, msg tea.Msg) {
	res, ok := msg.(logMsg)
	if !ok || res.feed != s.feed {
		return
	}
	var add []*logRow
	var last time.Time
	if n := len(s.buf); n > 0 {
		last = s.buf[n-1].time
	}
	for _, it := range res.items {
		var row *logRow
		if it.ended {
			if row = s.ended(it); row == nil {
				continue
			}
		} else {
			row = &logRow{member: it.member, time: it.line.Time, text: table.Clean(stripEscapes(it.line.Text))}
			if it.line.Stderr {
				row.style = table.Warn
			}
		}
		if row.time.IsZero() {
			row.time = last
		} else if row.time.After(last) {
			last = row.time
		}
		row.seq = s.next
		s.next++
		add = append(add, row)
	}
	slices.SortFunc(add, compareRows)
	s.add(add)
	m.issue(s.feed.wait)
	s.refresh(m)
}

// ended notes the end of a member's stream. It returns the row that tells of
// an error, nil if there is none or it is the closing line.
func (s *logs) ended(it logItem) (row *logRow) {
	it.member.open = false
	if it.err != nil {
		row = &logRow{member: it.member, text: table.Clean("error: " + it.err.Error()), style: table.Bad}
		if s.group == "" {
			row.seq, row.member = -1, nil
			s.end = row
			return nil
		}
	}
	if !slices.ContainsFunc(s.members, func(c *logMember) bool { return c.open }) {
		s.end = &logRow{seq: -1, text: "— log stream ended —", style: table.Dim}
	}
	return row
}

// add merges ordered rows into buf and, if they pass the filter, into rows,
// and drops the oldest beyond the capacity in lines or bytes.
func (s *logs) add(add []*logRow) {
	s.buf = mergeRows(s.buf, add)
	s.rows = mergeRows(s.rows, s.pick(add))
	for _, r := range add {
		s.bytes += len(r.text)
	}
	capacity := logCapacity
	if s.full {
		capacity = logFullCapacity
	}
	over := 0
	for ; over < len(s.buf)-1 && (len(s.buf)-over > capacity || s.bytes > logMaxBytes); over++ {
		s.bytes -= len(s.buf[over].text)
	}
	if over == 0 {
		return
	}
	s.dropped = true
	s.buf = dropRows(s.buf, over)
	gone := findRow(s.rows, s.buf[0])
	for _, r := range s.rows[:gone] {
		if r.hit {
			s.hits--
		}
	}
	s.rows = dropRows(s.rows, gone)
}

// pick returns those of rows that pass the applied filter, and marks and
// counts the ones that match the search.
func (s *logs) pick(rows []*logRow) []*logRow {
	var out []*logRow
	for _, r := range rows {
		if !s.passes(r) {
			continue
		}
		out = append(out, r)
		r.hit = s.applied.search != "" && strings.Contains(strings.ToLower(r.text), s.applied.search)
		if r.hit {
			s.hits++
		}
	}
	return out
}

// passes reports whether a line passes the applied filter.
func (s *logs) passes(r *logRow) bool {
	p := s.applied
	return p.filter == "" || strings.Contains(strings.ToLower(r.text), p.filter) ||
		p.names && strings.Contains(strings.ToLower(r.member.name), p.filter)
}

func (s *logs) close(*Model) {
	if s.feed != nil {
		s.feed.cancel()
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

func (s *logs) refresh(m *Model) {
	if s.feed == nil {
		s.start(m)
	} else {
		s.join(m)
	}
	want := logPatterns{strings.ToLower(s.filter.text), strings.ToLower(s.search.text), s.prefixed()}
	if s.stale || want != s.applied {
		s.applied, s.stale, s.hits = want, false, 0
		s.rows = s.pick(s.buf)
	}
	s.cols = s.layout(m.width)
	s.offset = s.index(s.top)
	if s.current != nil {
		s.cursor = s.index(s.current)
	}
	s.place(m)
}

// count returns the number of rows, the closing line included.
func (s *logs) count() int {
	if s.end != nil {
		return len(s.rows) + 1
	}
	return len(s.rows)
}

// row returns row i of count.
func (s *logs) row(i int) *logRow {
	if i == len(s.rows) {
		return s.end
	}
	return s.rows[i]
}

// index returns the index of a row, or of the next one still shown.
func (s *logs) index(r *logRow) int {
	switch {
	case r == nil:
		return 0
	case r.seq < 0:
		return len(s.rows)
	}
	return findRow(s.rows, r)
}

// place makes offset and cursor valid, with the cursor or else the followed
// end in view. Without rows, top and current keep the last position.
func (s *logs) place(m *Model) {
	n, height := s.count(), m.bodyHeight()
	if n == 0 {
		s.offset, s.cursor = 0, -1
		return
	}
	if s.cursor >= 0 {
		s.cursor = min(s.cursor, n-1)
		s.offset = max(min(s.offset, s.cursor), s.cursor-height+1)
	} else if s.follow {
		s.offset = n
	}
	s.offset = max(min(s.offset, n-height), 0)
	s.top, s.current = s.row(s.offset), nil
	if s.cursor >= 0 {
		s.current = s.row(s.cursor)
	}
}

// resume hides the cursor and follows the newest line.
func (s *logs) resume() {
	s.follow = true
	s.cursor, s.top, s.current = -1, nil, nil
}

func (s *logs) capturing() bool { return s.filter.typing || s.search.typing }

func (s *logs) key(m *Model, msg tea.KeyMsg) (bool, tea.Cmd) {
	s.notice = ""
	switch {
	case s.filter.typing:
		s.filter.key(msg)
		s.refresh(m)
		return true, nil
	case s.search.typing:
		s.search.key(msg)
		s.refresh(m)
		if msg.Type == tea.KeyEnter && s.search.text != "" {
			// The current line itself may be the match.
			s.jump(m, min(s.last(m)+1, len(s.rows)), -1)
		}
		return true, nil
	}
	switch msg.String() {
	case "/":
		s.search.open()
	case "&":
		s.filter.open()
	case "esc":
		switch {
		case s.search.text != "":
			s.search.text = ""
		case s.filter.text != "":
			s.filter.text = ""
		default:
			return false, nil
		}
		s.refresh(m)
	case "n", "N":
		if s.search.text == "" {
			return false, nil
		}
		s.nextMatch(m, msg.String() == "n")
	case "f":
		if s.follow {
			s.follow = false
		} else {
			s.resume()
		}
		s.place(m)
	case "G", "end":
		s.resume()
		s.place(m)
	case "S":
		s.toggleFull(m)
		s.refresh(m)
	default:
		if !s.navigate(msg.String(), m.bodyHeight()) {
			return false, nil
		}
		s.follow = false
		s.place(m)
	}
	return true, nil
}

// last returns the index of the row under the cursor, or of the last visible
// one when it is hidden.
func (s *logs) last(m *Model) int {
	if s.cursor >= 0 {
		return s.cursor
	}
	return min(s.offset+m.bodyHeight(), s.count()) - 1
}

// nextMatch moves to the next newer or older match. With the cursor hidden
// the visible rows count as not passed yet, except that nothing is newer than
// the followed end.
func (s *logs) nextMatch(m *Model, newer bool) {
	switch {
	case newer && s.follow:
		s.jump(m, len(s.rows)-1, 1)
	case newer && s.cursor < 0:
		s.jump(m, s.offset-1, 1)
	case newer:
		s.jump(m, s.cursor, 1)
	case s.cursor < 0:
		s.jump(m, min(s.last(m)+1, len(s.rows)), -1)
	default:
		s.jump(m, s.cursor, -1)
	}
}

// jump puts the cursor on the first match after row i in the direction of
// step, 1 or -1, and pauses following.
func (s *logs) jump(m *Model, i, step int) {
	for i += step; i >= 0 && i < len(s.rows); i += step {
		if s.rows[i].hit {
			s.cursor, s.follow = i, false
			s.place(m)
			return
		}
	}
	switch {
	case s.hits == 0:
		s.notice = "no match"
	case step > 0:
		s.notice = "no newer match"
	default:
		s.notice = "no older match"
	}
}

// navigate handles the movement keys. A hidden cursor appears on the last
// visible row when moving up, on the first when moving down; moving up from
// the first row hides it.
func (s *logs) navigate(key string, height int) bool {
	hidden, delta := s.cursor < 0, 0
	from := s.cursor
	switch key {
	case "up", "k":
		if delta = -1; hidden {
			from = min(s.offset+height, s.count())
		}
	case "pgup":
		if delta = -height; hidden {
			from = s.offset
		}
	case "down", "j":
		if delta = 1; hidden {
			from = s.offset - 1
		}
	case "pgdown":
		if delta = height; hidden {
			from = s.offset - 1
		}
	case "home", "g":
		if hidden {
			s.offset = 0
		} else {
			s.cursor = 0
		}
		return true
	default:
		return false
	}
	if s.count() == 0 {
		return true
	}
	if from == 0 && delta < 0 {
		s.cursor, s.offset = -1, 0
		return true
	}
	s.cursor = max(from+delta, 0)
	return true
}

func (s *logs) title(*Model) string {
	state := "paused"
	if s.follow {
		state = "following"
	}
	count := fmt.Sprintf("%d lines", len(s.buf))
	if s.filter.text != "" {
		count = fmt.Sprintf("%d of %s", len(s.rows), count)
	}
	if s.full {
		count += " since start"
		if s.dropped {
			count += " (oldest dropped)"
		}
	}
	if s.search.text != "" {
		unit := "matches"
		if s.hits == 1 {
			unit = "match"
		}
		count += fmt.Sprintf("  search: %s (%d %s)", s.search.text, s.hits, unit)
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
	switch {
	case s.search.typing:
		return s.search.prompt("search")
	case s.notice != "":
		return s.notice
	}
	full := "S since start"
	if s.full {
		full = "S last lines"
	}
	return s.filter.help("? help  ↑↓ move  / search  n next  N previous  & filter  " + full + "  f pause  G newest  q back")
}

func (s *logs) lines(m *Model, height int) []string {
	if s.count() == 0 {
		notice := "no log output yet"
		if len(s.buf) > 0 {
			notice = "no matching lines"
		}
		return []string{styled(table.Dim, m.fit(notice))}
	}
	var out []string
	for i := s.offset; i < s.count() && len(out) < height; i++ {
		out = append(out, s.line(m, s.row(i), i == s.cursor))
	}
	return out
}

// line renders a row. The selected one is reversed except for its matches.
func (s *logs) line(m *Model, r *logRow, selected bool) string {
	var b strings.Builder
	write := func(st table.Style, text string) {
		switch {
		case text == "":
		case selected && st != styleMatch:
			b.WriteString(styleSelected.Render(text))
		case st == table.Plain:
			b.WriteString(text)
		default:
			b.WriteString(styled(st, text))
		}
	}
	width := m.width
	if r.member != nil && s.prefixed() {
		if names := s.cols[0].Width; names > 0 {
			write(r.member.style, table.Pad(r.member.name, names-len(" |"), false)+" |")
			write(table.Plain, " ")
		}
		width = s.cols[1].Width
	}
	var found [][2]int
	if r != s.end {
		found = matches(r.text, s.applied.search)
	}
	for _, span := range highlight(r.text, found, width) {
		write(cmp.Or(span.Style, r.style), span.Text)
	}
	return b.String()
}

// highlight fits text into width cells and sets the byte ranges of found
// apart. The "…" of a cut text stands for the matches cut off.
func highlight(text string, found [][2]int, width int) []table.Span {
	const dots = "…"
	fitted := table.Pad(text, width, false)
	kept := len(fitted)
	cut := runewidth.StringWidth(text) > width
	if cut {
		kept = strings.LastIndex(fitted, dots)
	}
	var out []table.Span
	at := 0
	for _, f := range found {
		from, to := min(f[0], kept), f[1]
		if to > kept {
			to = kept + len(dots)
		}
		if from = max(from, at); from >= to {
			continue
		}
		out = append(out, table.Span{Text: fitted[at:from]}, table.Span{Text: fitted[from:to], Style: styleMatch})
		at = to
	}
	return append(out, table.Span{Text: fitted[at:]})
}

// matches returns the byte ranges of text that match needle, which is in
// lower case.
func matches(text, needle string) [][2]int {
	if needle == "" {
		return nil
	}
	var lower []byte
	var origin []int // offset in text of each byte of lower
	for i, r := range text {
		lower = utf8.AppendRune(lower, unicode.ToLower(r))
		for len(origin) < len(lower) {
			origin = append(origin, i)
		}
	}
	origin = append(origin, len(text))
	var out [][2]int
	for at := 0; ; {
		i := bytes.Index(lower[at:], []byte(needle))
		if i < 0 {
			return out
		}
		from := at + i
		at = from + len(needle)
		out = append(out, [2]int{origin[from], origin[at]})
	}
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
