package ui

import (
	"context"
	"errors"
	"fmt"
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

	logCall // set by until once the fake Logs function runs
	in      chan docker.LogLine
	end     chan error
}

// logCall is what the fake Logs function was called with.
type logCall struct {
	ctx  context.Context
	id   string
	tail int
	tty  bool
}

func newLogRun(t *testing.T, width, height int) *logRun {
	t.Helper()
	r := &logRun{t: t, msgs: make(chan tea.Msg, 100), in: make(chan docker.LogLine), end: make(chan error, 1)}
	started := func(ctx context.Context, id string, tail int, tty bool, emit func(docker.LogLine)) error {
		r.msgs <- logCall{ctx, id, tail, tty}
		for {
			select {
			case l := <-r.in:
				emit(l)
			case err := <-r.end:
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
	go func() {
		for _, l := range lines {
			r.in <- l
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
	if r.id != "solo" || r.tail != 200 || !r.tty {
		t.Errorf("Logs called with id %q, tail %d, tty %v", r.id, r.tail, r.tty)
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
	if r.id != "shop-a" || r.tty {
		t.Errorf("Logs called with id %q, tty %v", r.id, r.tty)
	}
	r.press("esc")
	if _, ok := r.m.top().(*procs); !ok {
		t.Errorf("esc led to %T, want the process view", r.m.top())
	}
}

func TestLogsNeedContainerRow(t *testing.T) {
	r := newLogRun(t, 140, 12)
	r.press("l", "t", "down", "l") // hidden cursor, then a group row
	if len(r.m.stack) != 0 {
		t.Errorf("l opened %T without a container", r.m.top())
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
