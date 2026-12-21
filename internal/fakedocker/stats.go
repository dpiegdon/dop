package fakedocker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// statsState holds what the stats endpoints serve. It has its own lock so
// that it is independent of the container list.
type statsState struct {
	mu         sync.Mutex
	containers map[string]*containerStats
	info       map[string]any // nil until SetInfo
	infoFail   int
	infoCount  int
}

// containerStats is what is served for one container.
type containerStats struct {
	stats  json.RawMessage // nil for none
	top    json.RawMessage // nil for none
	delay  time.Duration
	fail   int
	count  int
	psArgs string
}

// container returns the entry for id, creating it if needed. The caller
// holds s.mu.
func (s *statsState) container(id string) *containerStats {
	c := s.containers[id]
	if c == nil {
		c = &containerStats{}
		if s.containers == nil {
			s.containers = map[string]*containerStats{}
		}
		s.containers[id] = c
	}
	return c
}

// SetStats sets the stats document of a container, marshalled as given. It
// panics if raw cannot be marshalled. A nil raw removes the document. The
// container need not have been added with Set, and Remove does not affect it.
func (d *Daemon) SetStats(id string, raw any) {
	doc := mustMarshal(raw)
	d.stats.mu.Lock()
	defer d.stats.mu.Unlock()
	d.stats.container(id).stats = doc
}

// SetStatsDelay makes stats requests for a container wait before they are
// answered.
func (d *Daemon) SetStatsDelay(id string, delay time.Duration) {
	d.stats.mu.Lock()
	defer d.stats.mu.Unlock()
	d.stats.container(id).delay = delay
}

// FailStats makes stats requests for a container fail with an HTTP status
// code, or succeed again if code is 0.
func (d *Daemon) FailStats(id string, code int) {
	d.stats.mu.Lock()
	defer d.stats.mu.Unlock()
	d.stats.container(id).fail = code
}

// StatsRequests returns the number of stats requests seen for a container.
func (d *Daemon) StatsRequests(id string) int {
	d.stats.mu.Lock()
	defer d.stats.mu.Unlock()
	if c := d.stats.containers[id]; c != nil {
		return c.count
	}
	return 0
}

// SetInfo sets the machine size served by /info. Until it is called, /info
// fails.
func (d *Daemon) SetInfo(ncpu int, memTotal uint64) {
	d.stats.mu.Lock()
	defer d.stats.mu.Unlock()
	d.stats.info = map[string]any{"NCPU": ncpu, "MemTotal": memTotal}
}

// FailInfo makes /info fail with an HTTP status code, or succeed again if
// code is 0.
func (d *Daemon) FailInfo(code int) {
	d.stats.mu.Lock()
	defer d.stats.mu.Unlock()
	d.stats.infoFail = code
}

// InfoRequests returns the number of /info requests seen.
func (d *Daemon) InfoRequests() int {
	d.stats.mu.Lock()
	defer d.stats.mu.Unlock()
	return d.stats.infoCount
}

// SetTop sets the process list of a container. Nil titles remove it.
func (d *Daemon) SetTop(id string, titles []string, rows [][]string) {
	var doc json.RawMessage
	if titles != nil {
		doc = mustMarshal(map[string]any{"Titles": titles, "Processes": rows})
	}
	d.stats.mu.Lock()
	defer d.stats.mu.Unlock()
	d.stats.container(id).top = doc
}

// TopArgs returns the ps_args of the latest top request for a container.
func (d *Daemon) TopArgs(id string) string {
	d.stats.mu.Lock()
	defer d.stats.mu.Unlock()
	if c := d.stats.containers[id]; c != nil {
		return c.psArgs
	}
	return ""
}

func mustMarshal(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	doc, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("fakedocker: %v", err))
	}
	return doc
}

// registerStats adds the stats-related endpoints to mux.
func (d *Daemon) registerStats(mux *http.ServeMux) {
	mux.HandleFunc("GET /containers/{id}/stats", d.serveStats)
	mux.HandleFunc("GET /containers/{id}/top", d.serveTop)
	mux.HandleFunc("GET /info", d.serveInfo)
}

func (d *Daemon) serveStats(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var c containerStats
	d.stats.mu.Lock()
	if p := d.stats.containers[id]; p != nil {
		p.count++
		c = *p
	}
	d.stats.mu.Unlock()
	if c.delay > 0 {
		select {
		case <-time.After(c.delay):
		case <-r.Context().Done():
			return
		}
	}
	serveDoc(w, id, c.fail, c.stats)
}

func (d *Daemon) serveTop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var doc json.RawMessage
	d.stats.mu.Lock()
	if p := d.stats.containers[id]; p != nil {
		p.psArgs = r.URL.Query().Get("ps_args")
		doc = p.top
	}
	d.stats.mu.Unlock()
	serveDoc(w, id, 0, doc)
}

func (d *Daemon) serveInfo(w http.ResponseWriter, _ *http.Request) {
	d.stats.mu.Lock()
	d.stats.infoCount++
	info, fail := d.stats.info, d.stats.infoFail
	d.stats.mu.Unlock()
	if fail == 0 && info == nil {
		fail = http.StatusInternalServerError
	}
	if fail != 0 {
		writeJSON(w, fail, map[string]string{"message": "info unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// serveDoc answers with doc, with the failure code if that is not 0, or with
// 404 if there is no doc.
func serveDoc(w http.ResponseWriter, id string, fail int, doc json.RawMessage) {
	switch {
	case fail != 0:
		writeJSON(w, fail, map[string]string{"message": "injected failure for " + id})
	case doc == nil:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "No such container: " + id})
	default:
		writeJSON(w, http.StatusOK, doc)
	}
}
