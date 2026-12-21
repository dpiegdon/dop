package docker

import (
	"context"
	"errors"
	"net/http"
	"sort"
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
	Created      time.Time
	State        string // created, running, paused, restarting, exited, dead
	Health       string // "", starting, healthy, unhealthy
	Pid          int    // init process on the host, 0 when not running
	ExitCode     int
	OOMKilled    bool
	StartedAt    time.Time
	FinishedAt   time.Time
	RestartCount int
	NetworkMode  string
}

// Project returns the compose project name, or "" for a standalone container.
func (c *Container) Project() string { return c.Labels[LabelProject] }

// Service returns the compose service name, or "".
func (c *Container) Service() string { return c.Labels[LabelService] }

// Running reports whether the container has live processes.
func (c *Container) Running() bool { return c.State == "running" || c.State == "paused" }

// Store is the set of known containers, kept current by Run.
type Store struct {
	client *Client

	mu         sync.RWMutex
	containers map[string]*Container
	err        error

	// Changed receives a value (without blocking) whenever the set changes.
	Changed chan struct{}
}

// NewStore returns an empty store reading from client.
func NewStore(client *Client) *Store {
	return &Store{
		client:     client,
		containers: map[string]*Container{},
		Changed:    make(chan struct{}, 1),
	}
}

// Containers returns a snapshot sorted by name. The returned values must not
// be modified.
func (s *Store) Containers() []*Container {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Container, 0, len(s.containers))
	for _, c := range s.containers {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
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

// Sync replaces the store's contents with the daemon's current containers.
func (s *Store) Sync(ctx context.Context) error {
	ids, err := s.client.ListIDs(ctx)
	if err != nil {
		return err
	}
	fresh := make(map[string]*Container, len(ids))
	for _, id := range ids {
		c, err := s.client.Inspect(ctx, id)
		if isNotFound(err) {
			continue // removed between list and inspect
		}
		if err != nil {
			return err
		}
		fresh[c.ID] = c
	}
	s.mu.Lock()
	s.containers = fresh
	s.err = nil
	s.mu.Unlock()
	s.notify()
	return nil
}

func (s *Store) refresh(ctx context.Context, id string) {
	c, err := s.client.Inspect(ctx, id)
	if err != nil {
		if isNotFound(err) {
			s.remove(id)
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
// when the stream breaks. The first connection error is also returned through
// Err so a UI can show it.
func (s *Store) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		// Subscribe before the full sync so that nothing that happens
		// during the sync is missed; events seen twice are harmless.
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
		if backoff < 8*time.Second {
			backoff *= 2
		}
	}
}

func (s *Store) handle(ctx context.Context, ev Event) {
	if ev.Type != "container" || ev.Actor.ID == "" {
		return
	}
	// exec_* events fire for every health check and docker exec and never
	// change what dop shows.
	if strings.HasPrefix(ev.Action, "exec_") {
		return
	}
	if ev.Action == "destroy" {
		s.remove(ev.Actor.ID)
		return
	}
	s.refresh(ctx, ev.Actor.ID)
}

func isNotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code == http.StatusNotFound
}
