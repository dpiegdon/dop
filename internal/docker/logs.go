package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxLogLine is the length in bytes, timestamp included, at which a line is
// cut.
const maxLogLine = 64 << 10

// LogLine is one line of a container's log, without its line ending.
type LogLine struct {
	Stderr bool
	// Time is when the line was logged; zero unless LogOptions.Timestamps
	// is set and the line starts with a valid timestamp.
	Time time.Time
	Text string
}

// LogOptions control what Logs reads.
type LogOptions struct {
	Tail       int       // lines from before the call; negative for all
	Since      time.Time // leave out lines from before; zero for no limit
	TTY        bool      // Container.TTY; decides the stream's format
	Timestamps bool      // set LogLine.Time
}

// Logs passes the last lines of a container's log to emit, then new ones as
// they are written. It returns nil when the stream or ctx ends.
func (c *Client) Logs(ctx context.Context, id string, opts LogOptions, emit func(LogLine)) error {
	query := url.Values{
		"follow": {"1"}, "stdout": {"1"}, "stderr": {"1"}, "tail": {strconv.Itoa(opts.Tail)},
	}
	if opts.Tail < 0 {
		query.Set("tail", "all")
	}
	if !opts.Since.IsZero() {
		query.Set("since", fmt.Sprintf("%d.%09d", opts.Since.Unix(), opts.Since.Nanosecond()))
	}
	if opts.Timestamps {
		query.Set("timestamps", "1")
		plain := emit
		emit = func(l LogLine) { plain(splitTime(l)) }
	}
	resp, err := c.get(ctx, "/containers/"+url.PathEscape(id)+"/logs", query)
	if err == nil {
		defer resp.Body.Close()
		err = readLogs(resp.Body, opts.TTY, emit)
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// splitTime moves the timestamp at the start of a line's text to its Time.
func splitTime(l LogLine) LogLine {
	stamp, text, _ := strings.Cut(l.Text, " ")
	if t, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
		l.Time, l.Text = t, text
	}
	return l
}

// readLogs parses a log stream until it ends. Partial lines are emitted at
// the end.
func readLogs(r io.Reader, tty bool, emit func(LogLine)) error {
	stdout, stderr := &lineWriter{emit: emit}, &lineWriter{emit: emit, stderr: true}
	defer stdout.flush()
	defer stderr.flush()
	if tty {
		_, err := io.Copy(stdout, r)
		return err
	}
	// Each frame has an 8-byte header: stream number, three zero bytes and
	// the big-endian payload length.
	br := bufio.NewReader(r)
	var header [8]byte
	for {
		if _, err := io.ReadFull(br, header[:]); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("docker log stream: %w", err)
		}
		var w *lineWriter
		switch header[0] {
		case 0, 1:
			w = stdout
		case 2, 3: // 3 carries errors of the daemon itself
			w = stderr
		default:
			return fmt.Errorf("docker log stream: unknown stream %d", header[0])
		}
		if _, err := io.CopyN(w, br, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return fmt.Errorf("docker log stream: %w", err)
		}
	}
}

// lineWriter splits what is written to it into lines.
type lineWriter struct {
	stderr bool
	emit   func(LogLine)
	buf    []byte // the line so far, at most maxLogLine bytes
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for {
		line, rest, found := bytes.Cut(p, []byte{'\n'})
		w.buf = append(w.buf, line[:min(len(line), maxLogLine-len(w.buf))]...)
		if !found {
			return n, nil
		}
		w.end()
		p = rest
	}
}

func (w *lineWriter) end() {
	w.emit(LogLine{Stderr: w.stderr, Text: string(bytes.TrimSuffix(w.buf, []byte{'\r'}))})
	w.buf = w.buf[:0]
}

// flush emits an unfinished line.
func (w *lineWriter) flush() {
	if len(w.buf) > 0 {
		w.end()
	}
}
