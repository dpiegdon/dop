// Package docker holds a minimal Docker Engine API client and an in-memory
// container model that is kept current from the daemon's event stream.
//
// Only the few read-only endpoints dop needs are implemented, so the official
// client module and its dependency tree are not required.
package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// DefaultHost is used when neither a flag nor DOCKER_HOST names a daemon.
const DefaultHost = "unix:///var/run/docker.sock"

// Client talks to a Docker daemon over a unix socket.
type Client struct {
	http *http.Client
	host string
}

// NewClient returns a client for host, which must be a unix:// address. An
// empty host falls back to $DOCKER_HOST and then to DefaultHost.
func NewClient(host string) (*Client, error) {
	if host == "" {
		host = os.Getenv("DOCKER_HOST")
	}
	if host == "" {
		host = DefaultHost
	}
	path, ok := strings.CutPrefix(host, "unix://")
	if !ok {
		return nil, fmt.Errorf("unsupported docker host %q: only unix:// sockets are supported (metrics are read from the local cgroup tree)", host)
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &Client{
		host: host,
		http: &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dialer.DialContext(ctx, "unix", path)
				},
			},
		},
	}, nil
}

// Host returns the daemon address in use.
func (c *Client) Host() string { return c.host }

func (c *Client) get(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	u := "http://docker" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		var apiErr struct {
			Message string `json:"message"`
		}
		msg := strings.TrimSpace(string(body))
		if json.Unmarshal(body, &apiErr) == nil && apiErr.Message != "" {
			msg = apiErr.Message
		}
		return nil, &StatusError{Code: resp.StatusCode, Message: msg}
	}
	return resp, nil
}

// StatusError is a non-200 answer from the daemon.
type StatusError struct {
	Code    int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("docker: %d %s", e.Code, e.Message)
}

func (c *Client) getJSON(ctx context.Context, path string, query url.Values, out any) error {
	resp, err := c.get(ctx, path, query)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

// ListIDs returns the IDs of all containers, running or not.
func (c *Client) ListIDs(ctx context.Context) ([]string, error) {
	var list []struct {
		ID string `json:"Id"`
	}
	if err := c.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}}, &list); err != nil {
		return nil, err
	}
	ids := make([]string, len(list))
	for i, e := range list {
		ids[i] = e.ID
	}
	return ids, nil
}

// inspectJSON is the subset of the container inspect document dop reads.
type inspectJSON struct {
	ID           string `json:"Id"`
	Name         string
	Created      time.Time
	RestartCount int
	State        struct {
		Status     string
		Pid        int
		ExitCode   int
		OOMKilled  bool
		StartedAt  time.Time
		FinishedAt time.Time
		Health     *struct {
			Status string
		}
	}
	Config struct {
		Image  string
		Labels map[string]string
	}
	HostConfig struct {
		NetworkMode string
	}
}

// Inspect returns the current state of one container.
func (c *Client) Inspect(ctx context.Context, id string) (*Container, error) {
	var in inspectJSON
	if err := c.getJSON(ctx, "/containers/"+url.PathEscape(id)+"/json", nil, &in); err != nil {
		return nil, err
	}
	ct := &Container{
		ID:           in.ID,
		Name:         strings.TrimPrefix(in.Name, "/"),
		Image:        in.Config.Image,
		Labels:       in.Config.Labels,
		Created:      in.Created,
		State:        in.State.Status,
		Pid:          in.State.Pid,
		ExitCode:     in.State.ExitCode,
		OOMKilled:    in.State.OOMKilled,
		StartedAt:    in.State.StartedAt,
		FinishedAt:   in.State.FinishedAt,
		RestartCount: in.RestartCount,
		NetworkMode:  in.HostConfig.NetworkMode,
	}
	if in.State.Health != nil {
		ct.Health = in.State.Health.Status
	}
	return ct, nil
}

// Event is one entry of the daemon's event stream.
type Event struct {
	Type   string
	Action string
	Actor  struct {
		ID         string
		Attributes map[string]string
	}
	TimeNano int64 `json:"timeNano"`
}

// Events streams container events to fn until ctx ends or the stream breaks.
// ready is called once the stream is established, before the first event;
// an error from it ends the stream.
func (c *Client) Events(ctx context.Context, ready func() error, fn func(Event)) error {
	filters, _ := json.Marshal(map[string][]string{"type": {"container"}})
	resp, err := c.get(ctx, "/events", url.Values{"filters": {string(filters)}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if ready != nil {
		if err := ready(); err != nil {
			return err
		}
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var ev Event
		if err := dec.Decode(&ev); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("docker event stream: %w", err)
		}
		fn(ev)
	}
}
