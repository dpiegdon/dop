package docker_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
)

func logFrame(stream byte, payload string) string {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(payload)))
	return string(h) + payload
}

// logText marks stderr lines with "!".
func logText(l docker.LogLine) string {
	if l.Stderr {
		return "!" + l.Text
	}
	return l.Text
}

// readLog returns what Logs makes of a log response with the given body.
func readLog(t *testing.T, tty bool, body string) ([]string, error) {
	t.Helper()
	c := rawClient(t, map[string]string{"/containers/x/logs": body})
	var got []string
	err := c.Logs(context.Background(), "x", docker.LogOptions{Tail: 10, TTY: tty}, func(l docker.LogLine) { got = append(got, logText(l)) })
	return got, err
}

func TestLogParsing(t *testing.T) {
	const limit = 64 << 10
	long := strings.Repeat("x", limit+1000)
	for _, tt := range []struct {
		name string
		tty  bool
		body string
		want []string
	}{
		{"empty", false, "", nil},
		{"several lines in a frame", false, logFrame(1, "a\n\nb\n"), []string{"a", "", "b"}},
		{"line across frames", false, logFrame(1, "he") + logFrame(1, "llo\nwo") + logFrame(1, "rld\n"), []string{"hello", "world"}},
		{"interleaved partial lines", false, logFrame(1, "out ") + logFrame(2, "err ") + logFrame(1, "1\n") + logFrame(2, "2\n"), []string{"out 1", "!err 2"}},
		{"CRLF", false, logFrame(1, "a\r\nb\r") + logFrame(1, "\nc\rd\n"), []string{"a", "b", "c\rd"}},
		{"partial line at the end", false, logFrame(1, "a\nb") + logFrame(2, "c"), []string{"a", "!c", "b"}},
		{"terminal", true, "a\r\n\x01\x00b\r\nc", []string{"a", "\x01\x00b", "c"}},
		{"oversized line", false, logFrame(1, long) + logFrame(1, long+"\nnext\n"), []string{long[:limit], "next"}},
		{"oversized terminal line", true, long + "\nnext\n", []string{long[:limit], "next"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readLog(t, tt.tty, tt.body)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %.200q, want %.200q", got, tt.want)
			}
		})
	}
}

func TestLogBrokenStream(t *testing.T) {
	for name, body := range map[string]string{
		"cut header":     logFrame(1, "a\n") + "\x01\x00",
		"cut payload":    logFrame(1, "a\nbcd")[:11],
		"unknown stream": logFrame(1, "a\n") + logFrame(9, "b\n"),
	} {
		got, err := readLog(t, false, body)
		if err == nil || len(got) == 0 || got[0] != "a" {
			t.Errorf("%s: lines %q, error %v", name, got, err)
		}
	}
}

// logRecorder collects lines from a Logs call in the background.
type logRecorder struct {
	mu    sync.Mutex
	lines []string
	done  chan error
}

func followLogs(ctx context.Context, c *docker.Client, id string, tail int, tty bool) *logRecorder {
	r := &logRecorder{done: make(chan error, 1)}
	go func() {
		r.done <- c.Logs(ctx, id, docker.LogOptions{Tail: tail, TTY: tty}, func(l docker.LogLine) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.lines = append(r.lines, logText(l))
		})
	}()
	return r
}

func (r *logRecorder) wait(t *testing.T, want ...string) {
	t.Helper()
	waitFor(t, "log lines "+strings.Join(want, ","), func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return slices.Equal(r.lines, want)
	})
}

func (r *logRecorder) wantEnd(t *testing.T) {
	t.Helper()
	select {
	case err := <-r.done:
		if err != nil {
			t.Errorf("Logs returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Logs did not return")
	}
}

func TestLogsTailAndFollow(t *testing.T) {
	for _, tty := range []bool{false, true} {
		d, c := startFake(t)
		web := fakedocker.Container{ID: "web", Name: "web", State: "running", TTY: tty}
		d.Set(web, "")
		if ct, err := c.Inspect(context.Background(), "web"); err != nil || ct.TTY != tty {
			t.Fatalf("Inspect: %+v, %v; want TTY %v", ct, err, tty)
		}
		mark := "!"
		if tty {
			mark = "" // a terminal has one stream
		}
		for _, l := range []string{"one", "two", "three"} {
			d.AppendLog("web", false, l)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := followLogs(ctx, c, "web", 2, tty)
		r.wait(t, "two", "three")
		d.AppendLog("web", true, "four")
		r.wait(t, "two", "three", mark+"four")
		cancel()
		r.wantEnd(t)

		// A stopping container ends the stream.
		r = followLogs(context.Background(), c, "web", 1, tty)
		r.wait(t, mark+"four")
		web.State = "exited"
		d.Set(web, "die")
		r.wantEnd(t)

		// The log of a stopped one is still served.
		r = followLogs(context.Background(), c, "web", 1, tty)
		r.wantEnd(t)
		r.wait(t, mark+"four")
	}
}

func TestLogsEndOnRemoval(t *testing.T) {
	d, c := startFake(t)
	d.Set(fakedocker.Container{ID: "web", State: "running"}, "")
	d.AppendLog("web", false, "a")
	r := followLogs(context.Background(), c, "web", 5, false)
	r.wait(t, "a")
	d.Remove("web")
	r.wantEnd(t)
}

func TestLogsErrors(t *testing.T) {
	_, c := startFake(t)
	emit := func(docker.LogLine) { t.Error("unexpected line") }
	if err := c.Logs(context.Background(), "nope", docker.LogOptions{Tail: 5}, emit); err == nil || !strings.Contains(err.Error(), "No such container") {
		t.Errorf("unknown container: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Logs(ctx, "nope", docker.LogOptions{Tail: 5}, emit); err != nil {
		t.Errorf("cancelled before the start: %v", err)
	}
}

func TestLogTimestamps(t *testing.T) {
	at := time.Date(2026, 1, 10, 12, 0, 0, 123456789, time.UTC)
	for _, tty := range []bool{false, true} {
		d, c := startFake(t)
		d.Set(fakedocker.Container{ID: "web", State: "exited", TTY: tty}, "")
		d.AppendLogAt(at, "web", false, "two words")
		d.AppendLogAt(at.Add(time.Second), "web", false, "")
		read := func(stamps bool) (got []docker.LogLine) {
			opts := docker.LogOptions{Tail: 5, TTY: tty, Timestamps: stamps}
			if err := c.Logs(context.Background(), "web", opts, func(l docker.LogLine) { got = append(got, l) }); err != nil {
				t.Fatal(err)
			}
			return got
		}
		got := read(true)
		if len(got) != 2 || got[0].Text != "two words" || !got[0].Time.Equal(at) || got[1].Text != "" || !got[1].Time.Equal(at.Add(time.Second)) {
			t.Errorf("tty %v: with timestamps: %+v", tty, got)
		}
		got = read(false)
		if len(got) != 2 || got[0] != (docker.LogLine{Text: "two words"}) {
			t.Errorf("tty %v: without timestamps: %+v", tty, got)
		}
	}
}

func TestLogTimestampsUnparsable(t *testing.T) {
	c := rawClient(t, map[string]string{"/containers/x/logs": "yesterday a\n\n2026-01-10T12:00:00Z b\n"})
	var got []docker.LogLine
	err := c.Logs(context.Background(), "x", docker.LogOptions{TTY: true, Timestamps: true}, func(l docker.LogLine) { got = append(got, l) })
	if err != nil || len(got) != 3 {
		t.Fatalf("lines %+v, error %v", got, err)
	}
	if got[0] != (docker.LogLine{Text: "yesterday a"}) || got[1] != (docker.LogLine{}) || got[2].Text != "b" || got[2].Time.IsZero() {
		t.Errorf("lines %+v", got)
	}
}

func TestLogQuery(t *testing.T) {
	var query url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { query = r.URL.Query() }))
	defer srv.Close()
	c, err := docker.NewClient("tcp://" + srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 10, 12, 0, 0, 1020, time.UTC)
	for _, tt := range []struct {
		opts        docker.LogOptions
		tail, since string
	}{
		{docker.LogOptions{}, "0", ""},
		{docker.LogOptions{Tail: 200}, "200", ""},
		{docker.LogOptions{Tail: -1, Since: start}, "all", fmt.Sprintf("%d.000001020", start.Unix())},
	} {
		if err := c.Logs(context.Background(), "x", tt.opts, func(docker.LogLine) {}); err != nil {
			t.Fatal(err)
		}
		if query.Get("tail") != tt.tail || query.Get("since") != tt.since || query.Has("since") != (tt.since != "") {
			t.Errorf("%+v: query %v, want tail %q, since %q", tt.opts, query, tt.tail, tt.since)
		}
	}
}

func TestLogsSince(t *testing.T) {
	d, c := startFake(t)
	d.Set(fakedocker.Container{ID: "web", State: "exited"}, "")
	start := time.Date(2026, 1, 10, 12, 0, 0, 5000, time.UTC)
	d.AppendLogAt(start.Add(-time.Nanosecond), "web", false, "previous run")
	for i := range 300 {
		d.AppendLogAt(start.Add(time.Duration(i)*time.Second), "web", false, fmt.Sprint(i))
	}
	read := func(opts docker.LogOptions) (got []string) {
		if err := c.Logs(context.Background(), "web", opts, func(l docker.LogLine) { got = append(got, l.Text) }); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(docker.LogOptions{Tail: -1}); len(got) != 301 {
		t.Errorf("all: %d lines, want 301", len(got))
	}
	if got := read(docker.LogOptions{Tail: -1, Since: start}); len(got) != 300 || got[0] != "0" {
		t.Errorf("since the start: %d lines, want 300: %.50q", len(got), got)
	}
	if got := read(docker.LogOptions{Tail: 2, Since: start}); !slices.Equal(got, []string{"298", "299"}) {
		t.Errorf("tail since the start: %q", got)
	}
}
