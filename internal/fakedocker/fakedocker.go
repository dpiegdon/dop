// Package fakedocker is a tiny stand-in for the Docker daemon, serving the
// endpoints dop uses. It exists because Docker cannot run in every
// development environment; tests and cmd/dopfake use it.
package fakedocker

import (
	"encoding/json"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Container describes one fake container.
type Container struct {
	ID           string
	Name         string
	Image        string
	Labels       map[string]string
	State        string
	Health       string
	Pid          int
	ExitCode     int
	StartedAt    time.Time
	RestartCount int
	NetworkMode  string
}

// Daemon is a fake Docker daemon.
type Daemon struct {
	mu         sync.Mutex
	containers map[string]Container
	subs       map[chan []byte]struct{}
	server     *http.Server
}

// New returns a daemon with no containers.
func New() *Daemon {
	return &Daemon{
		containers: map[string]Container{},
		subs:       map[chan []byte]struct{}{},
	}
}

// Serve answers API requests on l until Close.
func (d *Daemon) Serve(l net.Listener) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", d.list)
	mux.HandleFunc("/containers/", d.inspect)
	mux.HandleFunc("/events", d.events)
	d.mu.Lock()
	d.server = &http.Server{Handler: mux}
	srv := d.server
	d.mu.Unlock()
	return srv.Serve(l)
}

// Close stops the server and ends all event streams.
func (d *Daemon) Close() {
	d.mu.Lock()
	srv := d.server
	d.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
}

// Set adds or replaces a container and emits an event with the given action
// ("start", "die", ...). An empty action emits nothing.
func (d *Daemon) Set(c Container, action string) {
	d.mu.Lock()
	d.containers[c.ID] = c
	d.mu.Unlock()
	d.Emit(c.ID, action)
}

// Remove deletes a container and emits "destroy".
func (d *Daemon) Remove(id string) {
	d.mu.Lock()
	delete(d.containers, id)
	d.mu.Unlock()
	d.Emit(id, "destroy")
}

// Emit sends a container event to all subscribers.
func (d *Daemon) Emit(id, action string) {
	if action == "" {
		return
	}
	msg, _ := json.Marshal(map[string]any{
		"Type":     "container",
		"Action":   action,
		"Actor":    map[string]any{"ID": id},
		"timeNano": time.Now().UnixNano(),
	})
	msg = append(msg, '\n')
	d.mu.Lock()
	defer d.mu.Unlock()
	for ch := range d.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

// Subscribers returns the number of open event streams.
func (d *Daemon) Subscribers() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.subs)
}

func (d *Daemon) list(w http.ResponseWriter, _ *http.Request) {
	d.mu.Lock()
	ids := make([]string, 0, len(d.containers))
	for id := range d.containers {
		ids = append(ids, id)
	}
	d.mu.Unlock()
	sort.Strings(ids)
	out := make([]map[string]any, len(ids))
	for i, id := range ids {
		out[i] = map[string]any{"Id": id}
	}
	writeJSON(w, http.StatusOK, out)
}

func (d *Daemon) inspect(w http.ResponseWriter, r *http.Request) {
	id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
	d.mu.Lock()
	c, found := d.containers[id]
	d.mu.Unlock()
	if !ok || !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "No such container: " + id})
		return
	}
	state := map[string]any{
		"Status":    c.State,
		"Pid":       c.Pid,
		"ExitCode":  c.ExitCode,
		"StartedAt": c.StartedAt.Format(time.RFC3339Nano),
	}
	if c.Health != "" {
		state["Health"] = map[string]any{"Status": c.Health}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Id":           c.ID,
		"Name":         "/" + c.Name,
		"Created":      c.StartedAt.Format(time.RFC3339Nano),
		"RestartCount": c.RestartCount,
		"State":        state,
		"Config":       map[string]any{"Image": c.Image, "Labels": c.Labels},
		"HostConfig":   map[string]any{"NetworkMode": c.NetworkMode},
	})
}

func (d *Daemon) events(w http.ResponseWriter, r *http.Request) {
	ch := make(chan []byte, 64)
	d.mu.Lock()
	d.subs[ch] = struct{}{}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.subs, ch)
		d.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			w.Write(msg)
			w.(http.Flusher).Flush()
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
