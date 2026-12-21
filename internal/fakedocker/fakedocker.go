// Package fakedocker is a stand-in for the Docker daemon that serves the
// endpoints dop uses, for tests and cmd/dopfake.
package fakedocker

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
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
	CPULimit     float64 // cores, 0 for none

	ImageID       string
	Path          string
	Args          []string
	Env           []string
	Ports         []Port
	Mounts        []Mount
	Networks      []Endpoint
	MemLimit      int64
	PidsLimit     int64 // 0 is reported as null, like the daemon does
	RestartPolicy string
	TTY           bool
}

// Daemon is a fake Docker daemon.
type Daemon struct {
	mu          sync.Mutex
	containers  map[string]Container
	networks    map[string]Network
	volumes     map[string]Volume
	images      map[string]Image
	requests    map[string]int
	holds       map[string]chan struct{}
	subs        map[chan []byte]struct{}
	server      *http.Server
	failInspect int
	stats       statsState
	logs        logState
}

// New returns a daemon with no containers, networks, volumes or images.
func New() *Daemon {
	return &Daemon{
		containers: map[string]Container{},
		networks:   map[string]Network{},
		volumes:    map[string]Volume{},
		images:     map[string]Image{},
		requests:   map[string]int{},
		holds:      map[string]chan struct{}{},
		subs:       map[chan []byte]struct{}{},
		stats:      statsState{containers: map[string]*containerStats{}},
		logs:       logState{containers: map[string]*containerLog{}},
	}
}

// Serve answers API requests on l until Close.
func (d *Daemon) Serve(l net.Listener) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", d.list)
	mux.HandleFunc("GET /containers/{id}/json", d.inspect)
	mux.HandleFunc("GET /containers/{id}/logs", d.serveLogs)
	mux.HandleFunc("GET /events", d.events)
	d.registerResources(mux)
	d.registerStats(mux)
	srv := &http.Server{Handler: d.observe(mux)}
	d.mu.Lock()
	d.server = srv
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
	if !running(c) {
		d.endLogs(c.ID)
	}
	d.Emit(c.ID, action)
}

// Remove deletes a container and emits "destroy".
func (d *Daemon) Remove(id string) {
	d.mu.Lock()
	attrs := d.containerAttrs(id)
	delete(d.containers, id)
	d.mu.Unlock()
	d.endLogs(id)
	d.EmitEvent("container", "destroy", id, attrs)
}

// Emit sends a container event to all subscribers. It carries the attributes
// the daemon would add: name and image, and exitCode for "die".
func (d *Daemon) Emit(id, action string) {
	d.mu.Lock()
	attrs := d.containerAttrs(id)
	if action == "die" {
		attrs["exitCode"] = strconv.Itoa(d.containers[id].ExitCode)
	}
	d.mu.Unlock()
	d.EmitEvent("container", action, id, attrs)
}

// containerAttrs returns the event attributes of a container; d.mu must be
// held.
func (d *Daemon) containerAttrs(id string) map[string]string {
	attrs := map[string]string{}
	if c, ok := d.containers[id]; ok {
		attrs["name"] = c.Name
		attrs["image"] = c.Image
	}
	return attrs
}

// EmitEvent sends an event of any kind ("container", "network", "volume",
// "image") to all subscribers. An empty action emits nothing.
func (d *Daemon) EmitEvent(kind, action, id string, attrs map[string]string) {
	if action == "" {
		return
	}
	now := time.Now()
	msg, _ := json.Marshal(map[string]any{
		"Type":     kind,
		"Action":   action,
		"Actor":    map[string]any{"ID": id, "Attributes": attrs},
		"time":     now.Unix(),
		"timeNano": now.UnixNano(),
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

func (d *Daemon) list(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, collect(d, d.containers, func(c Container) map[string]any {
		return map[string]any{"Id": c.ID}
	}))
}

// FailInspect makes the next n container inspect requests fail.
func (d *Daemon) FailInspect(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failInspect = n
}

func (d *Daemon) inspect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d.mu.Lock()
	c, found := d.containers[id]
	fail := d.failInspect > 0
	if fail {
		d.failInspect--
	}
	d.mu.Unlock()
	if fail {
		http.Error(w, "inspect failed", http.StatusInternalServerError)
		return
	}
	if !found {
		notFound(w, "No such container: %s", id)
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
	exposed, bindings := portsJSON(c.Ports)
	var pidsLimit any
	if c.PidsLimit != 0 {
		pidsLimit = c.PidsLimit
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Id":           c.ID,
		"Name":         "/" + c.Name,
		"Created":      c.StartedAt.Format(time.RFC3339Nano),
		"RestartCount": c.RestartCount,
		"State":        state,
		"Image":        c.ImageID,
		"Path":         c.Path,
		"Args":         c.Args,
		"Config": map[string]any{
			"Image":        c.Image,
			"Labels":       c.Labels,
			"Env":          c.Env,
			"ExposedPorts": exposed,
			"Tty":          c.TTY,
		},
		"HostConfig": map[string]any{
			"NetworkMode":   c.NetworkMode,
			"NanoCpus":      int64(c.CPULimit * 1e9),
			"Memory":        c.MemLimit,
			"PidsLimit":     pidsLimit,
			"RestartPolicy": map[string]any{"Name": c.RestartPolicy},
		},
		"Mounts": c.Mounts,
		"NetworkSettings": map[string]any{
			"Ports":    bindings,
			"Networks": endpointsJSON(c.Networks),
		},
	})
}

func (d *Daemon) events(w http.ResponseWriter, r *http.Request) {
	ch := make(chan []byte, 1024)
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
	_ = json.NewEncoder(w).Encode(v)
}

func notFound(w http.ResponseWriter, format string, args ...any) {
	writeJSON(w, http.StatusNotFound, map[string]string{"message": fmt.Sprintf(format, args...)})
}
