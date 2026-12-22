// Package docker holds a minimal Docker Engine API client and an in-memory
// model of containers, networks, volumes and images that is kept current from
// the daemon's event stream.
package docker

import (
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// DefaultHost is used when neither a flag nor DOCKER_HOST names a daemon.
const DefaultHost = "unix:///var/run/docker.sock"

// Client talks to a Docker daemon.
type Client struct {
	http    *http.Client
	host    string
	scheme  string // of request URLs
	local   bool
	timeout time.Duration // of a request for a document
}

// NewClient returns a client for host, a unix:// socket or a tcp:// address.
// An empty host falls back to $DOCKER_HOST and then to DefaultHost.
// $DOCKER_TLS_VERIFY and $DOCKER_CERT_PATH select TLS for tcp://.
func NewClient(host string) (*Client, error) {
	if host == "" {
		host = os.Getenv("DOCKER_HOST")
	}
	if host == "" {
		host = DefaultHost
	}
	network, addr, ok := strings.Cut(host, "://")
	if !ok || (network != "unix" && network != "tcp") || addr == "" {
		return nil, fmt.Errorf("unsupported docker host %q: use unix://PATH or tcp://HOST:PORT", host)
	}
	scheme := "http"
	var tlsCfg *tls.Config
	if network == "tcp" {
		home, _ := os.UserHomeDir() // tlsConfig reports an empty home if it needs one
		var err error
		tlsCfg, err = tlsConfig(os.Getenv("DOCKER_TLS_VERIFY"), os.Getenv("DOCKER_CERT_PATH"), home)
		if err != nil {
			return nil, err
		}
		if tlsCfg != nil {
			scheme = "https"
			if tlsCfg.ServerName, _, err = net.SplitHostPort(addr); err != nil {
				return nil, fmt.Errorf("docker host %q: %w", host, err)
			}
		}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &Client{
		host:    host,
		scheme:  scheme,
		local:   network == "unix",
		timeout: requestTimeout,
		http: &http.Client{
			Transport: &http.Transport{
				// The stats API source fetches many containers at once.
				MaxIdleConnsPerHost: 16,
				TLSClientConfig:     tlsCfg,
				TLSHandshakeTimeout: 5 * time.Second,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dialer.DialContext(ctx, network, addr)
				},
			},
		},
	}, nil
}

// SetTimeout changes how long a request for a document may take.
func (c *Client) SetTimeout(d time.Duration) { c.timeout = d }

// Host returns the daemon address in use.
func (c *Client) Host() string { return c.host }

// Local reports whether the daemon is reached through a unix socket, and so
// probably runs on this machine.
func (c *Client) Local() bool { return c.local }

// StatusError is a non-200 answer from the daemon.
type StatusError struct {
	Code    int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("docker: %d %s", e.Code, e.Message)
}

func (c *Client) get(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	u := c.scheme + "://docker" + path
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

const (
	// requestTimeout bounds a request for a document.
	requestTimeout = 10 * time.Second

	// maxDocument bounds a document, in bytes.
	maxDocument = 64 << 20
)

// getJSON decodes a document into out; it gives up after requestTimeout.
func (c *Client) getJSON(ctx context.Context, path string, query url.Values, out any) error {
	return c.getJSONWithin(ctx, c.timeout, path, query, out)
}

func (c *Client) getJSONWithin(ctx context.Context, timeout time.Duration, path string, query url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := c.get(ctx, path, query)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, maxDocument)).Decode(out)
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
	Image        string
	Path         string
	Args         []string
	RestartCount int
	State        struct {
		Status    string
		Pid       int
		ExitCode  int
		StartedAt time.Time
		Health    *struct {
			Status string
		}
	}
	Config struct {
		Image        string
		Labels       map[string]string
		Env          []string
		ExposedPorts map[string]struct{}
		Tty          bool
	}
	HostConfig struct {
		NetworkMode   string
		NanoCpus      int64
		CpuQuota      int64
		CpuPeriod     int64
		Memory        int64
		PidsLimit     int64 // null when unset, which leaves 0
		RestartPolicy struct {
			Name string
		}
	}
	Mounts          []Mount
	NetworkSettings struct {
		Ports    map[string][]portBindingJSON
		Networks map[string]endpointJSON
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
		State:        in.State.Status,
		Pid:          in.State.Pid,
		ExitCode:     in.State.ExitCode,
		StartedAt:    in.State.StartedAt,
		RestartCount: in.RestartCount,
		NetworkMode:  in.HostConfig.NetworkMode,

		ImageID:       in.Image,
		Command:       strings.TrimSpace(in.Path + " " + strings.Join(in.Args, " ")),
		Env:           in.Config.Env,
		Ports:         ports(in.Config.ExposedPorts, in.NetworkSettings.Ports),
		Mounts:        in.Mounts,
		Networks:      endpoints(in.NetworkSettings.Networks),
		MemLimit:      in.HostConfig.Memory,
		PidsLimit:     max(in.HostConfig.PidsLimit, 0),
		RestartPolicy: in.HostConfig.RestartPolicy.Name,
		TTY:           in.Config.Tty,
	}
	slices.SortFunc(ct.Mounts, func(a, b Mount) int { return cmp.Compare(a.Destination, b.Destination) })
	switch hc := in.HostConfig; {
	case hc.NanoCpus > 0:
		ct.CPULimit = float64(hc.NanoCpus) / 1e9
	case hc.CpuQuota > 0 && hc.CpuPeriod > 0:
		ct.CPULimit = float64(hc.CpuQuota) / float64(hc.CpuPeriod)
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
	Time     int64 `json:"time"` // seconds
	TimeNano int64 `json:"timeNano"`
}

// when returns the event's time, preferring the more precise field.
func (ev *Event) when() time.Time {
	if ev.TimeNano != 0 {
		return time.Unix(0, ev.TimeNano)
	}
	return time.Unix(ev.Time, 0)
}

// Events streams container, network, volume and image events to fn until ctx
// ends or the stream breaks. ready is called once the stream is established,
// before the first event; an error from it ends the stream.
func (c *Client) Events(ctx context.Context, ready func() error, fn func(Event)) error {
	filters, _ := json.Marshal(map[string][]string{
		"type": {string(KindContainer), string(KindNetwork), string(KindVolume), string(KindImage)},
	})
	resp, err := c.get(ctx, "/events", url.Values{"filters": {string(filters)}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := ready(); err != nil {
		return err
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
