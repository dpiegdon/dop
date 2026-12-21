package fakedocker

import (
	"encoding/binary"
	"net/http"
	"strconv"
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

// container returns the log of id, creating it if needed. The caller holds
// s.mu.
func (s *logState) container(id string) *containerLog {
	l := s.containers[id]
	if l == nil {
		l = &containerLog{changed: make(chan struct{})}
		if s.containers == nil {
			s.containers = map[string]*containerLog{}
		}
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

	// The stop count is read before the state, so that a stop in between
	// is noticed.
	d.logs.mu.Lock()
	l := d.logs.container(id)
	stops := l.stops
	pos := l.dropped
	if tail, err := strconv.Atoi(query.Get("tail")); err == nil && tail >= 0 {
		pos += max(len(l.lines)-tail, 0)
	}
	d.logs.mu.Unlock()

	d.mu.Lock()
	c, found := d.containers[id]
	d.mu.Unlock()
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "No such container: " + id})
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

// frame wraps payload the way the daemon multiplexes stdout (1) and
// stderr (2).
func frame(stream byte, payload string) []byte {
	b := make([]byte, 8, 8+len(payload))
	b[0] = stream
	binary.BigEndian.PutUint32(b[4:], uint32(len(payload)))
	return append(b, payload...)
}

func isTrue(s string) bool { return s == "1" || s == "true" }
