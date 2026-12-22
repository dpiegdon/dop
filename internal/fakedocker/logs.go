package fakedocker

import (
	"encoding/binary"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxLogLines is how many lines are kept per container.
const maxLogLines = 10000

// logState holds the containers' logs.
type logState struct {
	mu         sync.Mutex
	containers map[string]*containerLog
}

type containerLog struct {
	lines   []logLine
	dropped int           // lines removed from the front
	stops   int           // times the container stopped
	changed chan struct{} // closed and replaced on every change
}

type logLine struct {
	at     time.Time
	stderr bool
	text   string
}

// container returns the log of id, creating it if needed; s.mu must be held.
func (s *logState) container(id string) *containerLog {
	l := s.containers[id]
	if l == nil {
		l = &containerLog{changed: make(chan struct{})}
		s.containers[id] = l
	}
	return l
}

func (l *containerLog) wake() {
	close(l.changed)
	l.changed = make(chan struct{})
}

// AppendLog adds a line, given without its newline, to a container's log.
func (d *Daemon) AppendLog(id string, stderr bool, line string) {
	d.AppendLogAt(time.Now(), id, stderr, line)
}

// AppendLogAt is AppendLog for a line logged at the given time.
func (d *Daemon) AppendLogAt(at time.Time, id string, stderr bool, line string) {
	d.logs.mu.Lock()
	defer d.logs.mu.Unlock()
	l := d.logs.container(id)
	l.lines = append(l.lines, logLine{at, stderr, line})
	if n := len(l.lines) - maxLogLines; n > 0 {
		l.lines = l.lines[n:]
		l.dropped += n
	}
	l.wake()
}

// endLogs ends the streams following a container's log.
func (d *Daemon) endLogs(id string) {
	d.logs.mu.Lock()
	defer d.logs.mu.Unlock()
	l := d.logs.container(id)
	l.stops++
	l.wake()
}

func running(c Container) bool { return c.State == "running" || c.State == "paused" }

func (d *Daemon) serveLogs(w http.ResponseWriter, r *http.Request) {
	id, query := r.PathValue("id"), r.URL.Query()
	stdout, stderr := isTrue(query.Get("stdout")), isTrue(query.Get("stderr"))
	timestamps := isTrue(query.Get("timestamps"))
	if !stdout && !stderr {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "Bad parameters: you must choose at least one stream"})
		return
	}

	since, err := parseSince(query.Get("since"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "invalid value for \"since\": " + err.Error()})
		return
	}

	// Read the stop count before the state, to notice a stop in between.
	d.logs.mu.Lock()
	l := d.logs.container(id)
	stops := l.stops
	pos := l.dropped
	// As in the daemon, anything but a number means all.
	if tail, err := strconv.Atoi(query.Get("tail")); err == nil && tail >= 0 {
		pos += max(len(l.lines)-tail, 0)
	}
	d.logs.mu.Unlock()

	d.mu.Lock()
	c, found := d.containers[id]
	d.mu.Unlock()
	if !found {
		notFound(w, "No such container: %s", id)
		return
	}
	follow := isTrue(query.Get("follow")) && running(c)

	contentType := "application/vnd.docker.multiplexed-stream"
	if c.TTY {
		contentType = "application/vnd.docker.raw-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	for {
		d.logs.mu.Lock()
		pos = max(pos, l.dropped)
		lines := l.lines[pos-l.dropped:]
		pos += len(lines)
		changed, stopped := l.changed, l.stops != stops
		d.logs.mu.Unlock()

		for _, line := range lines {
			if line.at.Before(since) {
				continue
			}
			text := line.text
			if timestamps {
				text = line.at.UTC().Format("2006-01-02T15:04:05.000000000Z07:00") + " " + text
			}
			switch {
			case c.TTY:
				w.Write([]byte(text + "\r\n"))
			case line.stderr && stderr:
				w.Write(frame(2, text+"\n"))
			case !line.stderr && stdout:
				w.Write(frame(1, text+"\n"))
			}
		}
		w.(http.Flusher).Flush()
		if !follow || stopped {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		}
	}
}

// parseSince parses Unix seconds with an optional fraction; "" is the zero
// time.
func parseSince(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	whole, frac, _ := strings.Cut(s, ".")
	sec, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	nsec, err := strconv.ParseInt((frac + "000000000")[:9], 10, 64)
	return time.Unix(sec, nsec), err
}

// frame wraps payload the way the daemon multiplexes stdout (1) and
// stderr (2).
func frame(stream byte, payload string) []byte {
	b := make([]byte, 8, 8+len(payload))
	b[0] = stream
	binary.BigEndian.PutUint32(b[4:], uint32(len(payload)))
	return append(b, payload...)
}

func isTrue(s string) bool { return s == "1" || s == "true" }
