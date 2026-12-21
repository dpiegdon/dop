package ui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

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
	started := func(ctx context.Context, id string, opts docker.LogOptions, emit func(docker.LogLine)) error {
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
	r.m = New(table.Options{Flat: true}, Deps{Logs: started})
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
		if i := s.list.index(); i >= 0 {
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
	r.press("/", "F", "O", "O")
	r.wantBody("while typing", "error: Foo,POST /foo")
	r.press("enter")
	wantView(t, r.m, "2 of 3 lines", "filter: FOO")
	r.emit(docker.LogLine{Text: "nothing"}, docker.LogLine{Text: "more foo"})
	r.wantBody("new lines", "error: Foo,POST /foo,more foo")
	r.press("/", "x")
	r.wantBody("no match", "no matching lines")
	r.press("esc")
	r.wantBody("cleared", "error: Foo,POST /foo,nothing,more foo")
	r.logs() // esc did not pop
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

func TestLogsQuit(t *testing.T) {
	r := newLogRun(t, 140, 8)
	r.open()
	_, cmd := r.m.Update(key("q"))
	if cmd == nil {
		t.Fatal("q should quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("q should produce a quit message")
	}
}

func TestLogsWidth(t *testing.T) {
	r := newLogRun(t, 30, 8)
	r.open()
	r.emit(docker.LogLine{Text: strings.Repeat("long ", 30)}, docker.LogLine{Text: strings.Repeat("界", 40), Stderr: true},
		docker.LogLine{Text: "\ta\x1b[31m" + strings.Repeat("\t", 20)})
	r.press("up")
	for i, line := range strings.Split(r.m.View(), "\n") {
		if n := runewidth.StringWidth(stripANSI(line)); n > 30 {
			t.Errorf("line %d is %d cells wide", i, n)
		}
	}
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
	sort.Strings(ids)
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
	r.press("/", "l", "a", "t", "enter")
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
	r.press("/", "d", "b", "enter")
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
		for _, k := range []string{"up", "up"} {
			r.press(k)
			for i, line := range strings.Split(r.m.View(), "\n") {
				if n := runewidth.StringWidth(stripANSI(line)); n > width {
					t.Errorf("width %d: line %d is %d cells wide", width, i, n)
				}
			}
		}
		if width == 60 {
			wantView(t, r.m, long[:23]+"… | short", "shop-界"+strings.Repeat(" ", 17)+" | 界")
		}
	}
}
