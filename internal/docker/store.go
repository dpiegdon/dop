package docker

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Compose label names.
const (
	LabelProject = "com.docker.compose.project"
	LabelService = "com.docker.compose.service"
	LabelNumber  = "com.docker.compose.container-number"
)

// Container is dop's view of one container's metadata.
type Container struct {
	ID           string
	Name         string
	Image        string
	Labels       map[string]string
	State        string // created, running, paused, restarting, exited, dead
	Health       string // "", starting, healthy, unhealthy
	Pid          int    // init process on the host, 0 when not running
	ExitCode     int
	StartedAt    time.Time
	RestartCount int
	NetworkMode  string
	CPULimit     float64 // configured limit in cores, 0 for none

	ImageID       string     // "sha256:..."
	Command       string     // path and arguments joined by spaces
	Env           []string   // "KEY=value"
	Ports         []Port     // published and exposed, sorted by ContainerPort then Proto
	Mounts        []Mount    // sorted by Destination
	Networks      []Endpoint // sorted by NetworkName
	MemLimit      int64      // configured limit in bytes, 0 for none
	PidsLimit     int64      // configured limit, 0 for none
	RestartPolicy string     // no, always, unless-stopped, on-failure
	TTY           bool
}

// Project returns the compose project name, or "" for a standalone container.
func (c *Container) Project() string { return c.Labels[LabelProject] }

// Service returns the compose service name, or "".
func (c *Container) Service() string { return c.Labels[LabelService] }

// Running reports whether the container has live processes.
func (c *Container) Running() bool { return c.State == "running" || c.State == "paused" }

// Store is the set of known containers, networks, volumes and images, kept
// current by Run.
type Store struct {
	client *Client

	mu         sync.RWMutex
	containers map[string]*Container
	err        error

	networks []*Network
	volumes  []*Volume
	images   []*Image
	lists    map[Kind]*listState

	sizes         map[string]int64 // volume sizes by name, from the last fetch
	sizesAt       time.Time
	sizesFetching bool
	sizesStale    []string // volumes removed during the fetch

	log []LogEntry

	// relistDelay is how long events are collected before a re-list.
	relistDelay time.Duration

	// Changed receives a value, without blocking, whenever anything the
	// store holds changes.
	Changed chan struct{}
}

// NewStore returns an empty store reading from client.
func NewStore(client *Client) *Store {
	return &Store{
		client:     client,
		containers: map[string]*Container{},
		lists: map[Kind]*listState{
			KindNetwork: {},
			KindVolume:  {},
			KindImage:   {},
		},
		relistDelay: 300 * time.Millisecond,
		Changed:     make(chan struct{}, 1),
	}
}

// Containers returns a snapshot sorted by name. The returned values must not
// be modified.
func (s *Store) Containers() []*Container {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.SortedFunc(maps.Values(s.containers), func(a, b *Container) int { return cmp.Compare(a.Name, b.Name) })
}

// Err returns the current connection problem, or nil while connected.
func (s *Store) Err() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.err
}

func (s *Store) setErr(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
	s.notify()
}

func (s *Store) notify() {
	select {
	case s.Changed <- struct{}{}:
	default:
	}
}

// Sync replaces the store's contents with the daemon's current containers,
// networks, volumes and images.
func (s *Store) Sync(ctx context.Context) error {
	ids, err := s.client.ListIDs(ctx)
	if err != nil {
		return err
	}
	fresh := make(map[string]*Container, len(ids))
	var skipped []string
	for _, id := range ids {
		c, err := s.client.Inspect(ctx, id)
		switch {
		case isNotFound(err): // removed between list and inspect
			continue
		case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
			skipped = append(skipped, id) // one stuck container must not hide the others
			continue
		case err != nil:
			return err
		}
		fresh[c.ID] = c
	}
	var applies []func()
	for _, kind := range []Kind{KindNetwork, KindVolume, KindImage} {
		apply, err := s.fetchList(ctx, kind)
		if err != nil {
			return err
		}
		applies = append(applies, apply)
	}
	s.mu.Lock()
	s.containers = fresh
	for _, apply := range applies {
		apply()
	}
	s.err = nil
	s.mu.Unlock()
	s.notify()
	for _, id := range skipped {
		go s.refresh(ctx, id)
	}
	return nil
}

// A failed inspect is retried refreshRetries times, refreshRetryDelay apart.
const refreshRetries = 3

var refreshRetryDelay = time.Second

func (s *Store) refresh(ctx context.Context, id string) {
	s.refreshTry(ctx, id, 0)
}

// refreshTry is refresh with retries: a failed inspect would otherwise leave
// the container stale until its next event.
func (s *Store) refreshTry(ctx context.Context, id string, try int) {
	c, err := s.client.Inspect(ctx, id)
	if err != nil {
		switch {
		case isNotFound(err):
			s.remove(id)
		case ctx.Err() == nil && try < refreshRetries:
			time.AfterFunc(refreshRetryDelay, func() { s.refreshTry(ctx, id, try+1) })
		}
		return
	}
	s.mu.Lock()
	s.containers[c.ID] = c
	s.mu.Unlock()
	s.notify()
}

func (s *Store) remove(id string) {
	s.mu.Lock()
	delete(s.containers, id)
	s.mu.Unlock()
	s.notify()
}

// Run follows the event stream until ctx ends, reconnecting and resyncing
// when the stream breaks. Err reports the problem while disconnected.
func (s *Store) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		// Sync only once subscribed, so that no change is missed.
		err := s.client.Events(ctx,
			func() error {
				if err := s.Sync(ctx); err != nil {
					return err
				}
				backoff = time.Second
				return nil
			},
			func(ev Event) { s.handle(ctx, ev) },
		)
		if ctx.Err() != nil {
			return
		}
		s.setErr(err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, 8*time.Second)
	}
}

func (s *Store) handle(ctx context.Context, ev Event) {
	// Log first: a network disconnect entry needs the container's name,
	// which handling the event may drop.
	s.logEvent(ev)
	switch Kind(ev.Type) {
	case KindContainer:
		s.handleContainer(ctx, ev)
	case KindNetwork:
		switch ev.Action {
		case "connect", "disconnect":
			s.scheduleList(ctx, KindNetwork)
			if id := ev.Actor.Attributes["container"]; id != "" {
				s.refresh(ctx, id)
			}
		case "create", "destroy", "update", "remove":
			s.scheduleList(ctx, KindNetwork)
		}
	case KindVolume:
		switch ev.Action {
		case "destroy":
			// A new volume of the same name must not inherit the size.
			s.forgetVolumeSize(ev.Actor.ID)
			s.scheduleList(ctx, KindVolume)
		case "create":
			s.scheduleList(ctx, KindVolume)
		}
	case KindImage:
		switch ev.Action {
		case "push", "save":
		default:
			s.scheduleList(ctx, KindImage)
		}
	}
}

// quietActions are container events that never change a container; they
// are neither logged nor followed by an inspect. "top" among them is caused
// by listing a container's processes.
var quietActions = map[string]bool{
	"top": true, "resize": true, "attach": true, "detach": true, "export": true,
	"commit": true, "copy": true, "archive-path": true, "extract-to-dir": true,
}

func (s *Store) handleContainer(ctx context.Context, ev Event) {
	switch {
	case ev.Actor.ID == "":
	case strings.HasPrefix(ev.Action, "exec_"), quietActions[ev.Action]: // never change a container
	case ev.Action == "destroy":
		s.remove(ev.Actor.ID)
	default:
		s.refresh(ctx, ev.Actor.ID)
	}
}

func isNotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code == http.StatusNotFound
}
