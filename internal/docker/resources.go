package docker

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kind names a type of Docker object, as in the Type of an event.
type Kind string

// The kinds of objects dop knows.
const (
	KindContainer Kind = "container"
	KindNetwork   Kind = "network"
	KindVolume    Kind = "volume"
	KindImage     Kind = "image"
)

// Port is a container port. One published on several host addresses yields
// one Port per address.
type Port struct {
	ContainerPort int
	Proto         string // tcp, udp, sctp
	HostIP        string
	HostPort      int // 0 when exposed but not published
}

// Reachable reports whether the port is published on an address other
// hosts can connect to.
func (p Port) Reachable() bool {
	if p.HostPort == 0 {
		return false
	}
	ip := net.ParseIP(p.HostIP)
	return ip == nil || !ip.IsLoopback()
}

// Published returns the number of the container's reachable host ports; one
// published on several addresses counts once.
func (c *Container) Published() int {
	type hostPort struct {
		port  int
		proto string
	}
	seen := map[hostPort]bool{}
	for _, p := range c.Ports {
		if p.Reachable() {
			seen[hostPort{p.HostPort, p.Proto}] = true
		}
	}
	return len(seen)
}

// Mount is a file system mounted into a container.
type Mount struct {
	Type        string // bind, volume, tmpfs, ...
	Name        string // volume name, "" for other types
	Source      string
	Destination string
	RW          bool
}

// Endpoint is a container's attachment to a network.
type Endpoint struct {
	NetworkID   string
	NetworkName string
	IPv4        string
	IPv6        string
	MAC         string
	Aliases     []string
}

// Network is a Docker network.
type Network struct {
	ID       string
	Name     string
	Driver   string
	Scope    string
	Internal bool
	Subnets  []Subnet
	Options  map[string]string // driver options
	Labels   map[string]string
	Created  time.Time
}

// Subnet is an address range of a network.
type Subnet struct {
	CIDR    string
	Gateway string
}

// Project returns the compose project name, or "".
func (n *Network) Project() string { return n.Labels[LabelProject] }

// Volume is a Docker volume.
type Volume struct {
	Name       string
	Driver     string
	Mountpoint string
	Scope      string
	Labels     map[string]string
	Created    time.Time
	Size       int64 // bytes, -1 when not known (yet)
}

// Project returns the compose project name, or "".
func (v *Volume) Project() string { return v.Labels[LabelProject] }

// Image is a Docker image.
type Image struct {
	ID      string
	Tags    []string
	Size    int64
	Created time.Time
}

// Dangling reports whether the image has no tags.
func (i *Image) Dangling() bool { return len(i.Tags) == 0 }

type portBindingJSON struct {
	HostIP   string `json:"HostIp"`
	HostPort string
}

type endpointJSON struct {
	NetworkID         string
	IPAddress         string
	GlobalIPv6Address string
	MacAddress        string
	Aliases           []string
}

// ports merges exposed ports and bindings, both keyed like "80/tcp". A stopped
// container has no bindings.
func ports(exposed map[string]struct{}, bindings map[string][]portBindingJSON) []Port {
	var out []Port
	add := func(key string, b portBindingJSON) {
		num, proto, _ := strings.Cut(key, "/")
		port, err := strconv.Atoi(num)
		if err != nil {
			return
		}
		hostPort, _ := strconv.Atoi(b.HostPort)
		out = append(out, Port{
			ContainerPort: port,
			Proto:         cmp.Or(proto, "tcp"),
			HostIP:        b.HostIP,
			HostPort:      hostPort,
		})
	}
	for key, bs := range bindings {
		for _, b := range bs {
			add(key, b)
		}
		if len(bs) == 0 {
			add(key, portBindingJSON{})
		}
	}
	for key := range exposed {
		if _, ok := bindings[key]; !ok {
			add(key, portBindingJSON{})
		}
	}
	slices.SortFunc(out, func(a, b Port) int {
		return cmp.Or(
			cmp.Compare(a.ContainerPort, b.ContainerPort),
			cmp.Compare(a.Proto, b.Proto),
			cmp.Compare(a.HostIP, b.HostIP),
			cmp.Compare(a.HostPort, b.HostPort),
		)
	})
	return out
}

func endpoints(in map[string]endpointJSON) []Endpoint {
	var out []Endpoint
	for name, e := range in {
		out = append(out, Endpoint{
			NetworkID:   e.NetworkID,
			NetworkName: name,
			IPv4:        e.IPAddress,
			IPv6:        e.GlobalIPv6Address,
			MAC:         e.MacAddress,
			Aliases:     e.Aliases,
		})
	}
	slices.SortFunc(out, func(a, b Endpoint) int { return cmp.Compare(a.NetworkName, b.NetworkName) })
	return out
}

// parseTime returns the zero time for a missing or malformed value.
func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// ListNetworks returns all networks.
func (c *Client) ListNetworks(ctx context.Context) ([]*Network, error) {
	var list []struct {
		ID       string `json:"Id"`
		Name     string
		Driver   string
		Scope    string
		Internal bool
		Created  string
		Options  map[string]string
		Labels   map[string]string
		IPAM     struct {
			Config []struct {
				Subnet  string
				Gateway string
			}
		}
	}
	if err := c.getJSON(ctx, "/networks", nil, &list); err != nil {
		return nil, err
	}
	out := make([]*Network, len(list))
	for i, e := range list {
		n := &Network{
			ID:       e.ID,
			Name:     e.Name,
			Driver:   e.Driver,
			Scope:    e.Scope,
			Internal: e.Internal,
			Options:  e.Options,
			Labels:   e.Labels,
			Created:  parseTime(e.Created),
		}
		for _, sub := range e.IPAM.Config {
			n.Subnets = append(n.Subnets, Subnet{CIDR: sub.Subnet, Gateway: sub.Gateway})
		}
		out[i] = n
	}
	return out, nil
}

// ListVolumes returns all volumes. Their Size is -1; see VolumeSizes.
func (c *Client) ListVolumes(ctx context.Context) ([]*Volume, error) {
	var resp struct {
		Volumes []struct {
			Name       string
			Driver     string
			Mountpoint string
			Scope      string
			Labels     map[string]string
			CreatedAt  string
		}
	}
	if err := c.getJSON(ctx, "/volumes", nil, &resp); err != nil {
		return nil, err
	}
	out := make([]*Volume, len(resp.Volumes))
	for i, e := range resp.Volumes {
		out[i] = &Volume{
			Name:       e.Name,
			Driver:     e.Driver,
			Mountpoint: e.Mountpoint,
			Scope:      e.Scope,
			Labels:     e.Labels,
			Created:    parseTime(e.CreatedAt),
			Size:       -1,
		}
	}
	return out, nil
}

// ListImages returns all images except intermediate build layers.
func (c *Client) ListImages(ctx context.Context) ([]*Image, error) {
	var list []struct {
		ID       string `json:"Id"`
		RepoTags []string
		Size     int64
		Created  int64
	}
	if err := c.getJSON(ctx, "/images/json", nil, &list); err != nil {
		return nil, err
	}
	out := make([]*Image, len(list))
	for i, e := range list {
		out[i] = &Image{
			ID:      e.ID,
			Tags:    slices.DeleteFunc(e.RepoTags, func(t string) bool { return t == "<none>:<none>" }),
			Size:    e.Size,
			Created: time.Unix(e.Created, 0),
		}
	}
	return out, nil
}

// usageTimeout bounds the disk usage request.
const usageTimeout = 5 * time.Minute

// VolumeSizes returns the disk usage of volumes by name, without those whose
// size the daemon does not know. It can take long, as the daemon walks every
// volume's files.
func (c *Client) VolumeSizes(ctx context.Context) (map[string]int64, error) {
	type item struct {
		Name      string
		UsageData *struct {
			Size *int64
		}
	}
	// API 1.52 moved the list to VolumeUsage.Items, present only in verbose
	// answers, and 1.53 dropped the old field. Older daemons ignore verbose.
	var resp struct {
		Volumes     []item
		VolumeUsage struct {
			Items []item
		}
	}
	query := url.Values{"type": {"volume"}, "verbose": {"1"}}
	if err := c.getJSONWithin(ctx, usageTimeout, "/system/df", query, &resp); err != nil {
		return nil, err
	}
	sizes := map[string]int64{}
	for _, v := range append(resp.Volumes, resp.VolumeUsage.Items...) {
		if v.UsageData != nil && v.UsageData.Size != nil && *v.UsageData.Size >= 0 {
			sizes[v.Name] = *v.UsageData.Size
		}
	}
	return sizes, nil
}

// InspectRaw returns the daemon's inspect document for an object, indented
// with two spaces. Volumes are identified by name.
func (c *Client) InspectRaw(ctx context.Context, kind Kind, id string) ([]byte, error) {
	if id == "" {
		return nil, errors.New("inspect: empty id")
	}
	id = url.PathEscape(id)
	var path string
	switch kind {
	case KindContainer:
		path = "/containers/" + id + "/json"
	case KindNetwork:
		path = "/networks/" + id
	case KindVolume:
		path = "/volumes/" + id
	case KindImage:
		path = "/images/" + id + "/json"
	default:
		return nil, fmt.Errorf("inspect: unknown kind %q", kind)
	}
	resp, err := c.get(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDocument))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, bytes.TrimSpace(body), "", "  "); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// listState tracks the listing of one resource type. Listings can overlap (a
// resync and one caused by an event), so they are numbered in the order they
// were requested, and an answer older than the one in use is discarded.
type listState struct {
	started, applied uint64

	active bool // a relist goroutine is running
	dirty  bool // an event arrived since that goroutine's last request
}

// Networks returns a snapshot sorted by name. The returned values must not be
// modified.
func (s *Store) Networks() []*Network {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.networks)
}

// Volumes returns a snapshot sorted by name. The returned values must not be
// modified.
func (s *Store) Volumes() []*Volume {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.volumes)
}

// Images returns a snapshot sorted by first tag, followed by dangling images
// sorted by ID. The returned values must not be modified.
func (s *Store) Images() []*Image {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.images)
}

// fetchList lists one resource type. The returned function stores the result
// and must be called with s.mu held.
func (s *Store) fetchList(ctx context.Context, kind Kind) (apply func(), err error) {
	s.mu.Lock()
	st := s.lists[kind]
	st.started++
	seq := st.started
	s.mu.Unlock()

	var set func()
	switch kind {
	case KindNetwork:
		list, err := s.client.ListNetworks(ctx)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(list, func(a, b *Network) int {
			return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
		})
		set = func() { s.networks = list }
	case KindVolume:
		list, err := s.client.ListVolumes(ctx)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(list, func(a, b *Volume) int { return cmp.Compare(a.Name, b.Name) })
		set = func() {
			known := make(map[string]int64, len(s.sizes))
			for _, v := range list {
				if size, ok := s.sizes[v.Name]; ok {
					v.Size = size
					known[v.Name] = size
				}
			}
			s.volumes, s.sizes = list, known
		}
	case KindImage:
		list, err := s.client.ListImages(ctx)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(list, compareImages)
		set = func() { s.images = list }
	default:
		return nil, fmt.Errorf("cannot list kind %q", kind)
	}
	return func() {
		if seq > st.applied {
			st.applied = seq
			set()
		}
	}, nil
}

func compareImages(a, b *Image) int {
	switch {
	case a.Dangling() && b.Dangling():
		return cmp.Compare(a.ID, b.ID)
	case a.Dangling():
		return 1
	case b.Dangling():
		return -1
	}
	return cmp.Or(cmp.Compare(a.Tags[0], b.Tags[0]), cmp.Compare(a.ID, b.ID))
}

// scheduleList re-lists one resource type after relistDelay. Events arriving
// before the request share it; later ones cause another round, so the last
// event is always followed by a listing.
func (s *Store) scheduleList(ctx context.Context, kind Kind) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.lists[kind]
	st.dirty = true
	if !st.active {
		st.active = true
		go s.relist(ctx, kind, st)
	}
}

func (s *Store) relist(ctx context.Context, kind Kind, st *listState) {
	for {
		select {
		case <-ctx.Done():
		case <-time.After(s.relistDelay):
		}
		s.mu.Lock()
		if !st.dirty || ctx.Err() != nil {
			st.active = false
			s.mu.Unlock()
			return
		}
		st.dirty = false
		s.mu.Unlock()

		// On an error the old state stays until the next event or resync.
		if apply, err := s.fetchList(ctx, kind); err == nil {
			s.mu.Lock()
			apply()
			s.mu.Unlock()
			s.notify()
		}
	}
}

// RefreshVolumeSizes starts fetching the volume sizes in the background,
// unless a fetch is already running. Changed is notified when they are in.
func (s *Store) RefreshVolumeSizes(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sizesFetching {
		return
	}
	s.sizesFetching = true
	go s.fetchVolumeSizes(ctx)
}

func (s *Store) fetchVolumeSizes(ctx context.Context) {
	sizes, err := s.client.VolumeSizes(ctx)
	s.mu.Lock()
	s.sizesFetching = false
	if err != nil {
		s.sizesStale = nil
		s.mu.Unlock()
		return
	}
	// Sizes of volumes not listed (yet) are kept, as this may finish before
	// the first sync; the next listing drops those that are really gone.
	// A volume removed meanwhile may be back under its name, empty.
	for _, name := range s.sizesStale {
		delete(sizes, name)
	}
	s.sizes, s.sizesStale = sizes, nil
	s.sizesAt = time.Now()
	s.applyVolumeSizes()
	s.mu.Unlock()
	s.notify()
}

// applyVolumeSizes replaces the stored volumes, which callers of Volumes may
// be reading, by copies with the current sizes; s.mu must be held.
func (s *Store) applyVolumeSizes() {
	volumes := make([]*Volume, len(s.volumes))
	for i, old := range s.volumes {
		v := *old
		v.Size = -1
		if size, ok := s.sizes[v.Name]; ok {
			v.Size = size
		}
		volumes[i] = &v
	}
	s.volumes = volumes
}

func (s *Store) forgetVolumeSize(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sizes, name)
	if s.sizesFetching {
		s.sizesStale = append(s.sizesStale, name)
	}
}

// VolumeSizesAge returns the time since volume sizes were last fetched
// successfully, or the largest Duration if they never were.
func (s *Store) VolumeSizesAge() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.sizesAt.IsZero() {
		return math.MaxInt64
	}
	return time.Since(s.sizesAt)
}
