package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

// logRun drives a model the way bubbletea does: commands run in the
// background and their messages are fed back by until.
type logRun struct {
	t    *testing.T
	m    Model
	msgs chan tea.Msg

	logCall // the latest call of the fake Logs function, set by until
	calls   []logCall
}

// logCall is a call of the fake Logs function: its arguments, and channels
// for the lines it emits and the result it returns.
type logCall struct {
	ctx  context.Context
	id   string
	opts docker.LogOptions
	in   chan docker.LogLine
	end  chan error
}

func newLogRun(t *testing.T, width, height int) *logRun {
	t.Helper()
	r := &logRun{t: t, msgs: make(chan tea.Msg, 100)}
	fetch := func(ctx context.Context, id string, opts docker.LogOptions, emit func(docker.LogLine)) error {
		c := logCall{ctx, id, opts, make(chan docker.LogLine), make(chan error, 1)}
		r.msgs <- c
		for {
			select {
			case l := <-c.in:
				emit(l)
			case err := <-c.end:
				return err
			case <-ctx.Done():
				return nil
			}
		}
	}
	snap := snapshot(60, 30)
	snap.Entries[2].C.TTY = true // solo
	r.m = New(table.Options{Flat: true}, Deps{Logs: fetch})
	r.send(tea.WindowSizeMsg{Width: width, Height: height}, snap)
	return r
}

func (r *logRun) send(msgs ...tea.Msg) {
	for _, msg := range msgs {
		next, cmd := r.m.Update(msg)
		r.m = next.(Model)
		r.run(cmd)
	}
}

func (r *logRun) press(keys ...string) {
	for _, k := range keys {
		r.send(key(k))
	}
}

func (r *logRun) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				r.run(c)
			}
			return
		}
		r.msgs <- msg
	}()
}

// until feeds messages back until cond holds.
func (r *logRun) until(what string, cond func() bool) {
	r.t.Helper()
	timeout := time.After(5 * time.Second)
	for !cond() {
		select {
		case msg := <-r.msgs:
			switch msg := msg.(type) {
			case nil:
			case logCall:
				r.logCall = msg
				r.calls = append(r.calls, msg)
			default:
				r.send(msg)
			}
		case <-timeout:
			r.t.Fatalf("timed out waiting for %s:\n%s", what, r.m.View())
		}
	}
}

func (r *logRun) logs() *logs {
	r.t.Helper()
	s, ok := r.m.top().(*logs)
	if !ok {
		r.t.Fatalf("%T in front, want the log", r.m.top())
	}
	return s
}

// open shows the log of "solo".
func (r *logRun) open() {
	r.t.Helper()
	r.press("down", "down", "down", "l")
	r.until("the stream", func() bool { return r.ctx != nil })
}

// emit logs lines and waits until the screen has them.
func (r *logRun) emit(lines ...docker.LogLine) {
	r.t.Helper()
	s := r.logs()
	want := s.next + len(lines)
	in := r.in
	go func() {
		for _, l := range lines {
			in <- l
		}
	}()
	r.until("lines", func() bool { return s.next == want })
}

// numbered returns the lines "line 00i" for from <= i < to.
func numbered(from, to int) []docker.LogLine {
	var out []docker.LogLine
	for i := from; i < to; i++ {
		out = append(out, docker.LogLine{Text: fmt.Sprintf("line %03d", i)})
	}
	return out
}

// body returns the visible log lines.
func (r *logRun) body() string {
	lines := strings.Split(stripANSI(r.m.View()), "\n")
	var out []string
	for _, l := range lines[1 : len(lines)-1] {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, strings.TrimPrefix(l, "line "))
		}
	}
	return strings.Join(out, ",")
}

func (r *logRun) wantBody(what, want string) {
	r.t.Helper()
	if got := r.body(); got != want {
		r.t.Errorf("%s: body %q, want %q", what, got, want)
	}
}

func TestLogsOpenFromContainers(t *testing.T) {
	r := newLogRun(t, 140, 8)
	wantView(t, r.m, "l logs")
	r.open()
	if r.id != "solo" || r.opts != (docker.LogOptions{Tail: 200, TTY: true}) {
		t.Errorf("Logs called with id %q, %+v", r.id, r.opts)
	}
	wantView(t, r.m, "dop  solo  logs  following  0 lines", "no log output yet")
	r.emit(numbered(1, 3)...)
	wantView(t, r.m, "2 lines")
	r.wantBody("lines", "001,002")
}

func TestLogsOpenFromProcesses(t *testing.T) {
	r := newLogRun(t, 140, 8)
	r.press("down", "enter")
	if _, ok := r.m.top().(*procs); !ok {
		t.Fatalf("%T in front, want the process view", r.m.top())
	}
	wantView(t, r.m, "l logs")
	r.press("l")
	r.until("the stream", func() bool { return r.ctx != nil })
	if r.id != "shop-a" || r.opts.TTY {
		t.Errorf("Logs called with id %q, tty %v", r.id, r.opts.TTY)
	}
	r.press("esc")
	if _, ok := r.m.top().(*procs); !ok {
		t.Errorf("esc led to %T, want the process view", r.m.top())
	}
}

func TestLogsNeedCursor(t *testing.T) {
	r := newLogRun(t, 140, 12)
	r.press("l")
	if len(r.m.stack) != 0 {
		t.Errorf("l opened %T without a row", r.m.top())
	}
}

func TestLogsFollowAndPause(t *testing.T) {
	r := newLogRun(t, 140, 5) // three log lines
	r.open()
	r.emit(numbered(1, 10)...)
	r.wantBody("following", "007,008,009")
	r.emit(numbered(10, 11)...)
	r.wantBody("after a new line", "008,009,010")

	r.press("f")
	r.emit(numbered(11, 20)...)
	r.wantBody("paused", "008,009,010")
	wantView(t, r.m, "paused  19 lines")

	r.press("G")
	r.wantBody("resumed by G", "017,018,019")
	wantView(t, r.m, "following")
	r.press("f", "f")
	r.wantBody("resumed by f", "017,018,019")
	r.send(tea.WindowSizeMsg{Width: 140, Height: 7})
	r.wantBody("resized", "015,016,017,018,019")
}

func TestLogsCursor(t *testing.T) {
	r := newLogRun(t, 140, 5)
	r.open()
	r.emit(numbered(1, 10)...)
	at := func(what, want string) {
		t.Helper()
		s := r.logs()
		got := "hidden"
		if i := s.cursor; i >= 0 {
			got = strings.TrimPrefix(s.rows[i].text, "line ")
		}
		if got != want {
			t.Errorf("%s: cursor on %s, want %s", what, got, want)
		}
	}
	r.press("up")
	at("up", "009")
	wantView(t, r.m, "paused")
	r.press("up", "up", "up")
	at("up again", "006")
	r.emit(numbered(10, 12)...)
	at("new lines", "006")
	r.wantBody("new lines", "006,007,008")
	r.press("end")
	at("end", "hidden")
	r.wantBody("end", "009,010,011")
	r.press("pgup")
	at("pgup", "006")
	r.press("G", "g")
	at("g", "hidden")
	r.wantBody("g", "001,002,003")
	r.press("G", "down")
	at("down", "009")
}

func TestLogsFilter(t *testing.T) {
	r := newLogRun(t, 140, 6)
	r.open()
	r.emit(docker.LogLine{Text: "GET /"}, docker.LogLine{Text: "error: Foo"}, docker.LogLine{Text: "POST /foo"})
	r.press("&", "F", "O", "O")
	r.wantBody("while typing", "error: Foo,POST /foo")
	r.press("enter")
	wantView(t, r.m, "2 of 3 lines", "filter: FOO")
	r.emit(docker.LogLine{Text: "nothing"}, docker.LogLine{Text: "more foo"})
	r.wantBody("new lines", "error: Foo,POST /foo,more foo")
	r.press("&", "x")
	r.wantBody("no match", "no matching lines")
	r.press("esc") // cancels the change
	r.wantBody("cancelled", "error: Foo,POST /foo,more foo")
	r.press("&", "ctrl+u")
	r.wantBody("cleared while typing", "error: Foo,POST /foo,nothing,more foo") // the newest that fit
	r.press("enter")
	r.logs() // still open
}

func TestLogsStyleAndEscapes(t *testing.T) {
	r := newLogRun(t, 140, 6)
	r.open()
	r.emit(docker.LogLine{Text: "\x1b[1;32mok\x1b[0m\tdone\x07"}, docker.LogLine{Text: "bad", Stderr: true})
	r.wantBody("text", "ok    done?,bad")
	if s := r.logs(); s.rows[0].style != table.Plain || s.rows[1].style != table.Warn {
		t.Errorf("styles %v and %v, want plain and warn", s.rows[0].style, s.rows[1].style)
	}
}

func TestStripEscapes(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                                  "plain",
		"\x1b[31mred\x1b[0m":                     "red",
		"\x1b[38;5;12mx\x1b[Ky":                  "xy",
		"\x1b[?25lx":                             "x",
		"\x1b]0;title\x07x":                      "x",
		"\x1b]8;;http://a\x1b\\x\x1b]8;;\x1b\\y": "xy",
		"\x1b(Bx\x1b7y":                          "xy",
		"\x1b[31é":                               "é",
		"a\x1b":                                  "a",
		"a\x1b[3":                                "a",
		"a\x1b]0;open":                           "a",
		"a\tb":                                   "a    b",
	} {
		if got := stripEscapes(in); got != want {
			t.Errorf("stripEscapes(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLogsBufferCap(t *testing.T) {
	r := newLogRun(t, 140, 5)
	r.open()
	r.emit(numbered(0, logCapacity)...)
	r.press("up", "up")
	r.emit(numbered(logCapacity, logCapacity+10)...)
	s := r.logs()
	if len(s.buf) != logCapacity || s.buf[0].text != "line 010" {
		t.Errorf("%d lines from %q", len(s.buf), s.buf[0].text)
	}
	r.wantBody("cursor view after dropping", "4997,4998,4999")
	r.press("G", "f")
	r.emit(numbered(logCapacity+10, logCapacity+20)...)
	r.wantBody("paused view after dropping", "5007,5008,5009")
}

func TestLogsByteBudget(t *testing.T) {
	r := newLogRun(t, 140, 5)
	r.open()
	defer func(n int) { logMaxBytes = n }(logMaxBytes)
	logMaxBytes = 1 << 20
	long := strings.Repeat("x", 1<<14)
	var lines []docker.LogLine
	for i := range 70 {
		lines = append(lines, docker.LogLine{Text: long}, docker.LogLine{Text: fmt.Sprintf("short %02d", i)})
	}
	r.emit(lines...)
	s := r.logs()
	if s.bytes > logMaxBytes || len(s.buf) >= 140 || len(s.buf) < 100 {
		t.Errorf("%d lines, %d bytes kept", len(s.buf), s.bytes)
	}
	sum := 0
	for _, row := range s.buf {
		sum += len(row.text)
	}
	if sum != s.bytes || !s.dropped {
		t.Errorf("counted %d bytes, kept %d; dropped %v", s.bytes, sum, s.dropped)
	}
}

func TestLogsCloseCancels(t *testing.T) {
	r := newLogRun(t, 140, 8)
	r.open()
	r.emit(numbered(0, 1)...)
	r.press("esc")
	if len(r.m.stack) != 0 {
		t.Fatalf("esc left %T in front", r.m.top())
	}
	if r.ctx.Err() == nil {
		t.Error("esc did not cancel the stream")
	}
}

func TestLogsEnd(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want string
	}{{nil, "— log stream ended —"}, {errors.New("docker: 404 gone\n"), "error: docker: 404 gone?"}} {
		r := newLogRun(t, 140, 5)
		r.open()
		r.emit(numbered(1, 5)...)
		r.end <- tt.err
		r.until("the end", func() bool { return r.logs().end != nil })
		r.wantBody("ended", "003,004,"+tt.want)
		wantView(t, r.m, "4 lines")
	}

	r := newLogRun(t, 140, 5)
	r.open()
	r.end <- nil
	r.until("the end", func() bool { return r.logs().end != nil })
	r.wantBody("ended without output", "— log stream ended —")
}

func TestLogsQBack(t *testing.T) {
	r := newLogRun(t, 140, 8)
	r.open()
	if m := send(r.m, key("q")); len(m.stack) != 0 {
		t.Errorf("q should close the log: stack depth %d", len(m.stack))
	}
}

func TestLogsWidth(t *testing.T) {
	r := newLogRun(t, 30, 8)
	r.open()
	r.emit(docker.LogLine{Text: strings.Repeat("long ", 30)}, docker.LogLine{Text: strings.Repeat("界", 40), Stderr: true},
		docker.LogLine{Text: "\ta\x1b[31m" + strings.Repeat("\t", 20)})
	r.press("up")
	wantWidth(t, "log", r.m, 30)
}

var logEpoch = time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)

// at returns a line logged sec seconds after logEpoch.
func at(sec int, text string) docker.LogLine {
	return docker.LogLine{Time: logEpoch.Add(time.Duration(sec) * time.Second), Text: text}
}

// member returns a snapshot entry of a compose container.
func member(id, project, service, state string, started time.Time) table.Entry {
	return table.Entry{C: &docker.Container{ID: id, Name: id, State: state, StartedAt: started,
		Labels: map[string]string{docker.LabelProject: project, docker.LabelService: service}}}
}

// groupEntries has the rows shop, db, web ×2, web-1, web-2, (standalone),
// solo in the container table.
func groupEntries() []table.Entry {
	return []table.Entry{
		member("shop-web-1", "shop", "web", "running", logEpoch),
		member("shop-web-2", "shop", "web", "exited", logEpoch),
		member("shop-db", "shop", "db", "running", logEpoch),
		{C: &docker.Container{ID: "solo", Name: "solo", State: "running", StartedAt: logEpoch}},
	}
}

func (r *logRun) snapshot(entries ...table.Entry) {
	r.send(SnapshotMsg{Time: logEpoch, Entries: entries})
}

// openGroup shows the log of the group in the given row of groupEntries.
func openGroup(t *testing.T, width, row, streams int) *logRun {
	t.Helper()
	r := newLogRun(t, width, 12)
	r.press("t")
	r.snapshot(groupEntries()...)
	for range row {
		r.press("down")
	}
	r.press("l")
	r.waitCalls(streams)
	return r
}

func (r *logRun) waitCalls(n int) {
	r.t.Helper()
	r.until(fmt.Sprintf("%d streams", n), func() bool { return len(r.calls) >= n })
}

// use selects the latest stream of a container for emit and end.
func (r *logRun) use(id string) *logRun {
	r.t.Helper()
	for i := len(r.calls) - 1; i >= 0; i-- {
		if r.calls[i].id == id {
			r.logCall = r.calls[i]
			return r
		}
	}
	r.t.Fatalf("no stream of %s", id)
	return nil
}

// finish ends the selected stream.
func (r *logRun) finish(err error) {
	r.t.Helper()
	s, id := r.logs(), r.id
	r.end <- err
	r.until("the end of "+id, func() bool {
		for _, c := range s.members {
			if c.id == id {
				return !c.open
			}
		}
		return false
	})
}

func (r *logRun) callIDs() string {
	var ids []string
	for _, c := range r.calls {
		ids = append(ids, c.id)
	}
	slices.Sort(ids)
	return strings.Join(ids, ",")
}

func TestGroupLogsMembers(t *testing.T) {
	for _, tt := range []struct {
		row        int
		ids, title string
		tail       int
	}{
		{row: 1, ids: "shop-db,shop-web-1,shop-web-2", title: "dop  shop  logs  (3 containers)  following", tail: 66},
		{row: 3, ids: "shop-web-1,shop-web-2", title: "dop  web  logs  (2 containers)  following", tail: 100},
		{row: 6, ids: "solo", title: "dop  solo  logs  following", tail: 200},
	} {
		r := openGroup(t, 100, tt.row, strings.Count(tt.ids, ",")+1)
		if got := r.callIDs(); got != tt.ids {
			t.Errorf("row %d: streams of %s, want %s", tt.row, got, tt.ids)
		}
		for _, c := range r.calls {
			if c.opts != (docker.LogOptions{Tail: tt.tail, Timestamps: true}) {
				t.Errorf("row %d: %+v, want tail %d and timestamps", tt.row, c.opts, tt.tail)
			}
		}
		wantView(t, r.m, tt.title)
	}
}

func TestGroupLogsMinimalTail(t *testing.T) {
	r := newLogRun(t, 100, 12)
	r.press("t")
	var entries []table.Entry
	for i := range 15 {
		entries = append(entries, member(fmt.Sprintf("c%02d", i), "big", fmt.Sprintf("s%02d", i), "running", logEpoch))
	}
	r.snapshot(entries...)
	r.press("down", "l")
	r.waitCalls(15)
	if r.opts.Tail != 20 {
		t.Errorf("tail %d, want 20", r.opts.Tail)
	}
}

func TestGroupLogsPrefixAndOrder(t *testing.T) {
	r := openGroup(t, 100, 1, 3)
	r.use("shop-web-1").emit(at(1, "a"), at(4, "b"))
	r.use("shop-db").emit(at(0, "c"), at(2, "d"), at(4, "e"))
	r.use("shop-web-2").emit(at(3, "f"), at(9, "g"))
	r.wantBody("merged tails", strings.Join([]string{
		"shop-db    | c", "shop-web-1 | a", "shop-db    | d", "shop-web-2 | f",
		"shop-web-1 | b", "shop-db    | e", "shop-web-2 | g"}, ","))

	r.use("shop-db").emit(docker.LogLine{Text: "no time", Stderr: true})
	r.use("shop-web-1").emit(at(10, "later"))
	r.press("&", "l", "a", "t", "enter")
	r.wantBody("later", "shop-web-1 | later")
	r.press("esc")
	s := r.logs()
	if n := len(s.rows); s.rows[n-2].text != "no time" || s.rows[n-2].style != table.Warn || s.rows[n-1].text != "later" {
		t.Errorf("last rows %+v", s.rows[n-2:])
	}
	hues := map[table.Style]bool{}
	for _, c := range s.members {
		hues[c.style] = true
	}
	if len(hues) != 3 {
		t.Errorf("%d colours for 3 containers", len(hues))
	}
}

func TestGroupLogsInsertWhilePaused(t *testing.T) {
	r := openGroup(t, 100, 1, 3)
	for i := range 30 {
		r.use("shop-db").emit(at(10+i, fmt.Sprintf("n%02d", i)))
	}
	r.press("f")
	before := r.body()
	r.use("shop-web-1").emit(at(0, "early"), at(1, "early"))
	if got := r.body(); got != before {
		t.Errorf("paused view moved from %q to %q", before, got)
	}
}

func TestGroupLogsSingleMember(t *testing.T) {
	r := openGroup(t, 100, 6, 1)
	r.emit(at(0, "x"))
	r.wantBody("single", "x")

	// A second standalone container turns prefixes on.
	late := table.Entry{C: &docker.Container{ID: "late", Name: "late", State: "running", StartedAt: logEpoch}}
	r.snapshot(append(groupEntries(), late)...)
	r.waitCalls(2)
	r.wantBody("two", "solo | x")
	wantView(t, r.m, "dop  (standalone)  logs  (2 containers)")
}

func TestGroupLogsJoin(t *testing.T) {
	r := openGroup(t, 100, 3, 2) // service web
	entries := append(groupEntries(),
		member("shop-web-3", "shop", "web", "running", logEpoch.Add(time.Minute)),
		member("shop-web-4", "shop", "web", "created", time.Time{}),
		member("shop-cache", "shop", "cache", "running", logEpoch.Add(time.Minute)),
		member("blog-web", "blog", "web", "running", logEpoch.Add(time.Minute)))
	r.snapshot(entries...)
	r.waitCalls(3)
	if r.id != "shop-web-3" || r.opts.Tail != 0 {
		t.Errorf("joined %s with tail %d", r.id, r.opts.Tail)
	}
	r.snapshot(entries...)
	r.emit(at(0, "hello"))
	r.wantBody("joined", "shop-web-3 | hello")
	wantView(t, r.m, "(3 containers)")

	// A member that ended joins again when it is restarted, not before.
	r.use("shop-web-2").finish(nil)
	r.snapshot(entries...)
	entries[1] = member("shop-web-2", "shop", "web", "running", logEpoch.Add(time.Hour))
	r.snapshot(entries...)
	r.waitCalls(4)
	r.use("shop-web-2").emit(at(1, "again"))
	if got := r.callIDs(); got != "shop-web-1,shop-web-2,shop-web-2,shop-web-3" {
		t.Errorf("streams of %s", got)
	}
	wantView(t, r.m, "(3 containers)")
}

// Containers hidden by the table's filter when the log opens stay out until
// they are started again.
func TestGroupLogsHiddenContainers(t *testing.T) {
	r := newLogRun(t, 100, 12)
	r.press("t", "/", "d", "b", "enter")
	r.snapshot(groupEntries()...)
	r.press("down", "l")
	r.waitCalls(1)
	r.snapshot(groupEntries()...)
	r.emit(at(0, "x"))
	if got := r.callIDs(); got != "shop-db" {
		t.Errorf("streams of %s", got)
	}
	entries := groupEntries()
	entries[0].C.StartedAt = logEpoch.Add(time.Hour)
	r.snapshot(entries...)
	r.waitCalls(2)
	if r.id != "shop-web-1" {
		t.Errorf("%s joined", r.id)
	}
}

func TestGroupLogsCloseCancelsAll(t *testing.T) {
	r := openGroup(t, 100, 1, 3)
	r.press("esc")
	cancelled := 0
	for _, c := range r.calls {
		if c.ctx.Err() != nil {
			cancelled++
		}
	}
	if len(r.m.stack) != 0 || cancelled != 3 {
		t.Errorf("%d screens left, %d of 3 streams cancelled", len(r.m.stack), cancelled)
	}
}

func TestGroupLogsEnd(t *testing.T) {
	r := openGroup(t, 100, 1, 3)
	r.use("shop-web-1").finish(nil)
	r.use("shop-db").finish(errors.New("gone"))
	r.wantBody("two ended", "shop-db    | error: gone")
	r.use("shop-web-2").emit(at(0, "x"))
	rejectView(t, r.m, "log stream ended")
	r.use("shop-web-2").finish(nil)
	r.wantBody("all ended", "shop-db    | error: gone,shop-web-2 | x,— log stream ended —")

	entries := groupEntries()
	entries[1] = member("shop-web-2", "shop", "web", "running", logEpoch.Add(time.Hour))
	r.snapshot(entries...)
	r.waitCalls(4)
	rejectView(t, r.m, "log stream ended")
}

func TestGroupLogsFilterMatchesName(t *testing.T) {
	r := openGroup(t, 100, 1, 3)
	r.use("shop-db").emit(at(0, "x"), at(1, "y"))
	r.use("shop-web-1").emit(at(2, "z"), at(3, "to DB"))
	r.press("&", "d", "b", "enter")
	r.wantBody("filtered", "shop-db    | x,shop-db    | y,shop-web-1 | to DB")
}

func TestGroupLogsWidth(t *testing.T) {
	for _, width := range []int{60, 30, 12} {
		r := newLogRun(t, width, 12)
		r.press("t")
		long := "shop-a-very-long-container-name-1"
		r.snapshot(member("shop-界", "shop", "a", "running", logEpoch), member(long, "shop", "b", "running", logEpoch))
		r.press("down", "l")
		r.waitCalls(2)
		r.use(long).emit(at(0, strings.Repeat("long ", 30)), at(1, "short"))
		r.use("shop-界").emit(at(2, strings.Repeat("界", 40)))
		r.finish(errors.New(strings.Repeat("bad ", 30)))
		r.use(long).finish(nil)
		for range 2 {
			r.press("up")
			wantWidth(t, "group log", r.m, width)
		}
		if width == 60 {
			wantView(t, r.m, long[:23]+"… | short", "shop-界"+strings.Repeat(" ", 17)+" | 界")
		}
	}
}

// texts returns lines with the given texts.
func texts(lines ...string) []docker.LogLine {
	var out []docker.LogLine
	for _, l := range lines {
		out = append(out, docker.LogLine{Text: l})
	}
	return out
}

// colours turns on ANSI colours for a test.
func colours(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(2) // termenv.ANSI
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
}

// wantCurrent checks the text under the cursor, "" when it is hidden.
func (r *logRun) wantCurrent(what, want string) {
	r.t.Helper()
	s, got := r.logs(), ""
	if s.cursor >= 0 {
		got = s.row(s.cursor).text
	}
	if got != want {
		r.t.Errorf("%s: cursor on %q, want %q", what, got, want)
	}
}

func TestLogsSearchJumps(t *testing.T) {
	r := newLogRun(t, 140, 5) // three log lines
	r.open()
	r.emit(texts("foo 1", "a", "b", "Foo 2", "c", "d", "foo 3", "e", "f", "g")...)
	r.press("/", "f", "O", "o")
	wantView(t, r.m, "following", "search: fOo (3 matches)", "search: fOo█")
	r.wantBody("typing does not filter", "e,f,g")
	r.press("enter")
	r.wantCurrent("enter", "foo 3")
	r.wantBody("enter", "foo 3,e,f")
	wantView(t, r.m, "paused  10 lines  search: fOo (3 matches)")

	r.press("n")
	r.wantCurrent("n on the newest", "foo 3")
	wantView(t, r.m, "no newer match")
	r.press("N")
	r.wantCurrent("N", "Foo 2")
	rejectView(t, r.m, "no newer match")
	r.press("N", "N")
	r.wantCurrent("N on the oldest", "foo 1")
	wantView(t, r.m, "no older match")
	r.press("n")
	r.wantCurrent("n", "Foo 2")

	r.emit(texts("foo 4", "h")...)
	r.wantCurrent("new lines", "Foo 2")
	r.wantBody("new lines", "a,b,Foo 2")
	wantView(t, r.m, "(4 matches)")

	// The current line itself is the nearest match.
	r.press("/", "enter")
	r.wantCurrent("same search", "Foo 2")

	r.press("G", "n")
	r.wantCurrent("n while following", "")
	wantView(t, r.m, "following", "no newer match")
	r.press("N")
	r.wantCurrent("N while following", "foo 4")

	r.press("/", "x", "enter")
	r.wantCurrent("no match", "foo 4")
	wantView(t, r.m, "(0 matches)", "no match")
}

func TestLogsSearchHiddenCursor(t *testing.T) {
	r := newLogRun(t, 140, 5)
	r.open()
	r.emit(texts("x1", "x2", "x3", "x4", "x5")...)
	r.press("/", "x", "enter", "G", "f", "n")
	r.wantCurrent("n takes the first visible", "x3")
	r.press("G", "f", "N")
	r.wantCurrent("N takes the last visible", "x5")
	r.press("G", "g", "/", "enter")
	r.wantCurrent("enter takes the last visible", "x3")
	r.press("esc", "n")
	wantView(t, r.m, "paused  5 lines ")
	r.wantCurrent("n without a search", "x3")
}

func TestLogsSearchWithFilter(t *testing.T) {
	r := newLogRun(t, 140, 8)
	r.open()
	r.emit(texts("get a", "put a", "get b", "get a", "put b")...)
	r.press("&", "g", "e", "t", "enter", "/", "a", "enter")
	r.wantBody("filtered", "get a,get b,get a")
	wantView(t, r.m, "3 of 5 lines  search: a (2 matches)", "filter: get")
	r.press("N")
	if s := r.logs(); s.cursor != 0 {
		t.Errorf("N led to row %d, want 0", s.cursor)
	}
	r.emit(texts("put a", "get a")...)
	wantView(t, r.m, "4 of 7 lines  search: a (3 matches)")

	r.press("esc")
	rejectView(t, r.m, "search:")
	wantView(t, r.m, "filter: get")
	r.press("esc")
	wantView(t, r.m, "7 lines")
	r.wantCurrent("esc keeps the cursor", "get a")
	r.press("esc")
	if len(r.m.stack) != 0 {
		t.Errorf("the third esc left %T in front", r.m.top())
	}
}

func TestLogsPromptsTakeAllKeys(t *testing.T) {
	r := newLogRun(t, 140, 8)
	r.open()
	r.press("/", "q", "&", "S", "n", "esc", "&", "/", "q")
	if s := r.logs(); s.search.text != "" || s.filter.text != "/q" || s.full {
		t.Errorf("search %q, filter %q, full %v", s.search.text, s.filter.text, s.full)
	}
	r.press("enter", "q")
	if len(r.m.stack) != 0 {
		t.Error("q should close the log with a filter set")
	}
}

// The place in the log survives a filter that matches nothing.
func TestLogsFilterKeepsPlace(t *testing.T) {
	r := newLogRun(t, 140, 5)
	r.open()
	r.emit(numbered(1, 10)...)
	r.press("up", "up", "up", "up", "&", "x", "esc")
	r.wantCurrent("cleared", "line 006")
	r.wantBody("cleared", "006,007,008")
}

func TestLogsHighlight(t *testing.T) {
	colours(t)
	const on, off = "\x1b[30;43m", "\x1b[0m"
	r := newLogRun(t, 60, 8)
	r.open()
	r.emit(docker.LogLine{Text: "a \x1b[31mFoo\x1b[0m foo"}, docker.LogLine{Text: "bad foo", Stderr: true}, docker.LogLine{Text: "end"})
	r.press("/", "f", "o", "o")
	view := r.m.View()
	for _, want := range []string{"a " + on + "Foo" + off + " " + on + "foo" + off, "\x1b[33mbad " + off + on + "foo" + off} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%q", want, view)
		}
	}
	r.press("enter")
	if view, want := r.m.View(), "\x1b[7mbad "+off+on+"foo"+off+"\x1b[7m "; !strings.Contains(view, want) {
		t.Errorf("selected line lacks %q:\n%q", want, view)
	}
	r.wantBody("text", "a Foo foo,bad foo,end")
}

func TestGroupLogsHighlight(t *testing.T) {
	colours(t)
	r := openGroup(t, 60, 1, 3)
	r.use("shop-db").emit(at(0, "db up"), docker.LogLine{Time: logEpoch, Text: strings.Repeat("long ", 20) + "db", Stderr: true})
	r.use("shop-web-1").emit(at(1, strings.Repeat("界db", 40)), at(2, "none"))
	before := stripANSI(r.m.View())
	r.press("/", "d", "b", "enter")
	view := r.m.View()
	// The name is not searched and keeps its colour.
	members := r.logs().members
	db := members[slices.IndexFunc(members, func(c *logMember) bool { return c.name == "shop-db" })]
	if want := styled(db.style, "shop-db    |"); !strings.Contains(view, want+" "+styled(styleMatch, "db")+" up") {
		t.Errorf("view lacks the coloured name and match:\n%q", view)
	}
	if !strings.Contains(view, styled(styleMatch, "…")) {
		t.Errorf("a match in the cut part should highlight the dots:\n%q", view)
	}
	if s := r.logs(); s.hits != 3 {
		t.Errorf("%d matches, want 3", s.hits)
	}
	wantWidth(t, "search", r.m, 60)
	body := func(v string) string { _, v, _ = strings.Cut(v, "\n"); return v[:strings.LastIndex(v, "\n")] }
	for i, l := range strings.Split(body(stripANSI(view)), "\n") {
		if want := strings.Split(body(before), "\n")[i]; strings.TrimRight(l, " ") != strings.TrimRight(want, " ") {
			t.Errorf("highlighting changed line %d from %q to %q", i, want, l)
		}
	}
}

func TestHighlight(t *testing.T) {
	for _, tt := range []struct {
		text, needle string
		width        int
		want         string // matches in brackets
	}{
		{"abcabc", "bc", 8, "a[bc]a[bc]  "},
		{"aaa", "aa", 3, "[aa]a"},
		{"abcdef", "ef", 5, "abcd[…]"},
		{"abcdef", "de", 5, "abc[d…]"},
		{"abcdefefef", "ef", 5, "abcd[…]"},
		{"abcdef", "ab", 5, "[ab]cd…"},
		{"İKx ȺX", "x", 9, "İK[x] Ⱥ[X]   "}, // lower case differs in length
		{"界界界", "界", 4, "[界][…] "},
		{"a…b…c", "b", 4, "a…[b]…"},
		{"abc", "", 4, "abc "},
		{"abc", "a", 1, "[…]"},
	} {
		got := ""
		for _, s := range highlight(tt.text, matches(tt.text, tt.needle), tt.width) {
			if s.Style == styleMatch {
				s.Text = "[" + s.Text + "]"
			}
			got += s.Text
		}
		if got != tt.want {
			t.Errorf("%q in %q at width %d: %q, want %q", tt.needle, tt.text, tt.width, got, tt.want)
		}
	}
}

func TestLogsSinceStart(t *testing.T) {
	r := newLogRun(t, 140, 5)
	r.open()
	r.emit(numbered(1, 10)...)
	r.press("up", "&", "l", "enter", "/", "9", "enter")
	tail := r.logCall
	r.press("S")
	wantView(t, r.m, "following  0 of 0 lines since start  search: 9 (0 matches)", "S last lines")
	r.waitCalls(2)
	if tail.ctx.Err() == nil {
		t.Error("S did not cancel the previous stream")
	}
	started := r.m.snap.Entries[2].C.StartedAt
	if want := (docker.LogOptions{Tail: -1, Since: started, TTY: true}); r.id != "solo" || started.IsZero() || r.opts != want {
		t.Errorf("Logs called with id %q, %+v, want %+v", r.id, r.opts, want)
	}
	r.emit(numbered(1, 100)...)
	wantView(t, r.m, "following  99 of 99 lines since start  search: 9 (19 matches)")
	r.wantBody("since start", "097,098,099")
	r.press("N", "N")
	r.wantCurrent("N", "line 098")

	r.press("S")
	r.waitCalls(3)
	if r.opts != (docker.LogOptions{Tail: 200, TTY: true}) {
		t.Errorf("back to the tail with %+v", r.opts)
	}
	r.emit(numbered(50, 52)...)
	r.wantBody("tail", "050,051")
	rejectView(t, r.m, "lines since start")
}

// Lines read from a stream before S must not show up after it.
func TestLogsSinceStartIgnoresOldStream(t *testing.T) {
	r := newLogRun(t, 140, 5)
	r.open()
	s := r.logs()
	old := logMsg{feed: s.feed, items: []logItem{{member: s.members[0], line: docker.LogLine{Text: "old"}}, {member: s.members[0], ended: true}}}
	r.press("S")
	r.send(old)
	if len(s.buf) != 0 || s.end != nil || !s.members[0].open {
		t.Errorf("%d lines, end %v, open %v", len(s.buf), s.end, s.members[0].open)
	}
}

func TestLogsSinceStartCap(t *testing.T) {
	r := newLogRun(t, 140, 5)
	r.open()
	r.press("S", "/", "0", "0", "0", "enter")
	r.waitCalls(2)
	s := r.logs()
	n := 0
	add := func(lines int) {
		msg := logMsg{feed: s.feed}
		for range lines {
			msg.items = append(msg.items, logItem{member: s.members[0], line: docker.LogLine{Text: fmt.Sprintf("line %06d", n)}})
			n++
		}
		r.send(msg)
	}
	for n < logFullCapacity {
		add(logFullBatch)
	}
	wantView(t, r.m, "200000 lines since start  search: 000 (1460 matches)")
	r.wantBody("full", "199997,199998,199999")
	r.press("N")
	r.wantCurrent("N", "line 199000")
	add(1500)
	if len(s.buf) != logFullCapacity || s.buf[0].text != "line 001500" {
		t.Errorf("%d lines from %q", len(s.buf), s.buf[0].text)
	}
	wantView(t, r.m, "200000 lines since start (oldest dropped)")
	r.wantCurrent("after dropping", "line 199000")
	hits := 0
	for _, row := range s.buf {
		if strings.Contains(row.text, "000") {
			hits++
		}
	}
	if s.hits != hits {
		t.Errorf("%d matches counted, want %d", s.hits, hits)
	}
}

func TestGroupLogsSinceStart(t *testing.T) {
	r := openGroup(t, 120, 1, 3)
	entries := groupEntries()
	for i, e := range entries {
		e.C.StartedAt = logEpoch.Add(-time.Duration(i) * time.Hour)
	}
	r.snapshot(entries...)
	r.press("S")
	r.waitCalls(6)
	for _, e := range entries[:3] {
		want := docker.LogOptions{Tail: -1, Since: e.C.StartedAt, Timestamps: true}
		if r.use(e.C.ID); r.opts != want {
			t.Errorf("%s: %+v, want %+v", r.id, r.opts, want)
		}
	}
	r.use("shop-web-1").emit(at(1, "a"), at(4, "b"))
	r.use("shop-db").emit(at(0, "c"), at(4, "d"), at(9, "e"))
	r.wantBody("merged", "shop-db    | c,shop-web-1 | a,shop-web-1 | b,shop-db    | d,shop-db    | e")
	wantView(t, r.m, "(3 containers)  following  5 lines since start")

	// One that starts later is shown from its start.
	late := member("shop-new", "shop", "new", "running", logEpoch.Add(time.Minute))
	r.snapshot(append(entries, late)...)
	r.waitCalls(7)
	if want := (docker.LogOptions{Tail: -1, Since: late.C.StartedAt, Timestamps: true}); r.id != "shop-new" || r.opts != want {
		t.Errorf("joined %s with %+v", r.id, r.opts)
	}

	r.press("S")
	r.waitCalls(11)
	for _, c := range r.calls[7:] {
		if c.opts != (docker.LogOptions{Tail: 50, Timestamps: true}) {
			t.Errorf("back to the tail of %s with %+v", c.id, c.opts)
		}
	}
}

// A paused cursor on the closing line stays at the end when it goes away.
func TestGroupLogsCursorOnClosingLine(t *testing.T) {
	r := openGroup(t, 100, 6, 1)
	r.emit(at(0, "a"), at(1, "b"))
	r.finish(nil)
	r.press("up")
	r.wantCurrent("up", "— log stream ended —")
	entries := groupEntries()
	entries[3].C.StartedAt = logEpoch.Add(time.Hour)
	r.snapshot(entries...)
	r.waitCalls(2)
	r.wantCurrent("restarted", "b")
}

// Backlogs of several containers arrive one after the other and overlap.
func BenchmarkGroupLogsBacklog(b *testing.B) {
	const lines, members = 60000, 3
	for b.Loop() {
		m := New(table.Options{}, Deps{})
		var ids []string
		for i := range members {
			ids = append(ids, fmt.Sprint("c", i))
		}
		s := newGroupLogs("shop", ids).(*logs)
		s.full = true
		m.push(s)
		s.filter.text, s.search.text = "e", "timeout"
		for _, c := range s.members {
			for n := 0; n < lines; n += logBatch {
				msg := logMsg{feed: s.feed}
				for i := range logBatch {
					msg.items = append(msg.items, logItem{member: c, line: at(n+i, "GET /some/path of usual length, answered within 12 ms")})
				}
				s.message(&m, msg)
				m.pending = nil
			}
		}
		if len(s.rows) != lines*members {
			b.Fatalf("%d rows", len(s.rows))
		}
		s.close(&m)
	}
}
