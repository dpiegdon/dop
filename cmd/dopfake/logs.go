package main

import (
	"fmt"
	"strings"
	"time"
)

// logBacklog is how many log entries a container has at program start.
const logBacklog = 600

// logEntry is what a container logs at once.
type logEntry struct {
	stderr bool
	text   string // may hold several lines
}

// seedLogs gives a container a log from before now.
func (s *sim) seedLogs(c *container, now time.Time) {
	last := now
	if c.State != "running" {
		last = c.Started.Add(20 * time.Minute)
	}
	for i := logBacklog; i > 0; i-- {
		s.log(c, last.Add(-time.Duration(i)*logInterval(c)))
	}
	if c.State != "running" {
		s.appendLog(c, last, traceback)
	}
	c.nextLog = now
}

// stepLogs logs an entry for a running container when one is due.
func (s *sim) stepLogs(c *container, now time.Time) {
	if now.Before(c.nextLog) {
		return
	}
	s.log(c, now)
	c.nextLog = now.Add(time.Duration((0.5 + s.rng.Float64()) * float64(logInterval(c))))
}

// log logs a made-up entry.
func (s *sim) log(c *container, now time.Time) { s.appendLog(c, now, s.logEntry(c, now)) }

func (s *sim) appendLog(c *container, now time.Time, e logEntry) {
	for line := range strings.SplitSeq(e.text, "\n") {
		s.d.AppendLogAt(now, c.ID, e.stderr, line)
	}
}

// logInterval is the mean time between a container's log entries.
func logInterval(c *container) time.Duration {
	switch image, _, _ := strings.Cut(c.Image, ":"); image {
	case "nginx":
		return 700 * time.Millisecond
	case "shop-worker", "alpine":
		return 1500 * time.Millisecond
	case "postgres":
		return 5 * time.Second
	}
	return 15 * time.Second
}

var traceback = logEntry{true, `Traceback (most recent call last):
  File "/app/worker.py", line 88, in run
    job.execute()
  File "/app/jobs.py", line 41, in execute
    resp = client.post(url, json=payload, timeout=5)
TimeoutError: upstream did not answer within 5s`}

// logEntry makes up what a container logs at now.
func (s *sim) logEntry(c *container, now time.Time) logEntry {
	pick := func(options ...string) string { return options[s.rng.IntN(len(options))] }
	now = now.UTC()
	stamp := now.Format("2006-01-02 15:04:05.000")
	switch image, _, _ := strings.Cut(c.Image, ":"); image {
	case "nginx":
		if s.rng.IntN(25) == 0 {
			return logEntry{true, fmt.Sprintf(`%s [warn] 7#7: *%d an upstream response is buffered to a temporary file /var/cache/nginx/proxy_temp/%d`,
				now.Format("2006/01/02 15:04:05"), s.rng.IntN(90000), s.rng.IntN(1000))}
		}
		return logEntry{false, fmt.Sprintf(`172.18.0.1 - - [%s] "%s HTTP/1.1" %s %d "-" "%s"`,
			now.Format("02/Jan/2006:15:04:05 -0700"),
			pick("GET /", "GET /products?page=2", "GET /static/app.js", "POST /cart", "GET /api/orders/1841"),
			pick("200", "200", "200", "200", "304", "404"), 200+s.rng.IntN(40000),
			pick("Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0", "curl/8.14.1", "kube-probe/1.33"))}
	case "postgres":
		// Postgres logs everything to stderr.
		return logEntry{true, stamp + pick(
			" UTC [27] LOG:  checkpoint starting: time",
			fmt.Sprintf(" UTC [27] LOG:  checkpoint complete: wrote %d buffers (1.8%%); 0 WAL file(s) added, 0 removed, 1 recycled", 100+s.rng.IntN(900)),
			fmt.Sprintf(" UTC [41] LOG:  duration: %d.310 ms  statement: SELECT * FROM orders WHERE status = 'open'", 200+s.rng.IntN(800)))}
	case "shop-worker":
		job := 40000 + s.rng.IntN(9999)
		switch s.rng.IntN(12) {
		case 0:
			return traceback
		case 1:
			return logEntry{false, fmt.Sprintf("%s \x1b[33mWARNING\x1b[0m job %d retried", stamp, job)}
		}
		return logEntry{false, fmt.Sprintf("%s \x1b[32mINFO\x1b[0m job %d %s done in %d ms",
			stamp, job, pick("send_mail", "resize_image", "sync_stock"), 20+s.rng.IntN(900))}
	case "redis":
		return logEntry{false, "1:M " + now.Format("02 Jan 2006 15:04:05.000") + pick(
			" * 100 changes in 300 seconds. Saving...", " * Background saving terminated with success")}
	case "alpine":
		return logEntry{false, "tick " + now.Format(time.TimeOnly)}
	}
	return logEntry{true, fmt.Sprintf(`time=%s level=info msg="%s"`, now.Format(time.RFC3339), pick("request completed", "compaction finished", "configuration reloaded"))}
}
