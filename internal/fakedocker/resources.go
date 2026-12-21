package fakedocker

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// Port is a container port; HostPort 0 means exposed but not published.
type Port struct {
	ContainerPort int
	Proto         string
	HostIP        string
	HostPort      int
}

// Mount is a file system mounted into a container.
type Mount struct {
	Type        string
	Name        string `json:",omitempty"`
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

// Network describes one fake network.
type Network struct {
	ID       string
	Name     string
	Driver   string
	Scope    string
	Internal bool
	Subnets  []Subnet
	Options  map[string]string
	Labels   map[string]string
	Created  time.Time
}

// Subnet is an address range of a network.
type Subnet struct {
	CIDR    string
	Gateway string
}

// Volume describes one fake volume.
type Volume struct {
	Name       string
	Driver     string
	Mountpoint string
	Scope      string
	Labels     map[string]string
	Created    time.Time
	Size       int64 // reported by /system/df, -1 for unknown
}

// Image describes one fake image.
type Image struct {
	ID      string
	Tags    []string
	Size    int64
	Created time.Time
}

// SetNetwork adds or replaces a network and emits an event with the given
// action. An empty action emits nothing.
func (d *Daemon) SetNetwork(n Network, action string) {
	d.mu.Lock()
	d.networks[n.ID] = n
	d.mu.Unlock()
	d.EmitEvent("network", action, n.ID, networkAttrs(n))
}

// RemoveNetwork deletes a network and emits "destroy".
func (d *Daemon) RemoveNetwork(id string) {
	d.mu.Lock()
	n := d.networks[id]
	delete(d.networks, id)
	d.mu.Unlock()
	d.EmitEvent("network", "destroy", id, networkAttrs(n))
}

// Connect attaches a container to a network and emits "connect". The
// NetworkID and NetworkName of ep are filled in. It does nothing if either
// object is unknown.
func (d *Daemon) Connect(networkID, containerID string, ep Endpoint) {
	d.setEndpoint(networkID, containerID, &ep)
}

// Disconnect detaches a container from a network and emits "disconnect". It
// does nothing if either object is unknown.
func (d *Daemon) Disconnect(networkID, containerID string) {
	d.setEndpoint(networkID, containerID, nil)
}

func (d *Daemon) setEndpoint(networkID, containerID string, ep *Endpoint) {
	d.mu.Lock()
	n, okN := d.networks[networkID]
	c, okC := d.containers[containerID]
	if !okN || !okC {
		d.mu.Unlock()
		return
	}
	// Build a new slice: the old one may be shared with the caller of Set.
	var eps []Endpoint
	for _, e := range c.Networks {
		if e.NetworkID != n.ID && e.NetworkName != n.Name {
			eps = append(eps, e)
		}
	}
	action := "disconnect"
	if ep != nil {
		action = "connect"
		ep.NetworkID, ep.NetworkName = n.ID, n.Name
		eps = append(eps, *ep)
	}
	c.Networks = eps
	d.containers[containerID] = c
	d.mu.Unlock()
	attrs := networkAttrs(n)
	attrs["container"] = containerID
	d.EmitEvent("network", action, networkID, attrs)
}

func networkAttrs(n Network) map[string]string {
	return map[string]string{"name": n.Name, "type": n.Driver}
}

// SetVolume adds or replaces a volume and emits an event with the given
// action. An empty action emits nothing.
func (d *Daemon) SetVolume(v Volume, action string) {
	d.mu.Lock()
	d.volumes[v.Name] = v
	d.mu.Unlock()
	d.EmitEvent("volume", action, v.Name, map[string]string{"driver": v.Driver})
}

// RemoveVolume deletes a volume and emits "destroy".
func (d *Daemon) RemoveVolume(name string) {
	d.mu.Lock()
	v := d.volumes[name]
	delete(d.volumes, name)
	d.mu.Unlock()
	d.EmitEvent("volume", "destroy", name, map[string]string{"driver": v.Driver})
}

// SetImage adds or replaces an image and emits an event with the given
// action. An empty action emits nothing.
func (d *Daemon) SetImage(i Image, action string) {
	d.mu.Lock()
	d.images[i.ID] = i
	d.mu.Unlock()
	d.EmitEvent("image", action, i.ID, imageAttrs(i))
}

// RemoveImage deletes an image and emits "delete".
func (d *Daemon) RemoveImage(id string) {
	d.mu.Lock()
	delete(d.images, id)
	d.mu.Unlock()
	// The daemon has no tag left to name the image by at this point.
	d.EmitEvent("image", "delete", id, imageAttrs(Image{ID: id}))
}

func imageAttrs(i Image) map[string]string {
	if len(i.Tags) > 0 {
		return map[string]string{"name": i.Tags[0]}
	}
	return map[string]string{"name": i.ID}
}

// Requests returns how many requests were made for a URL path, such as
// "/images/json".
func (d *Daemon) Requests(path string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.requests[path]
}

// Hold makes requests for a URL path wait until release is called, which must
// happen exactly once.
func (d *Daemon) Hold(path string) (release func()) {
	ch := make(chan struct{})
	d.mu.Lock()
	d.holds[path] = ch
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		delete(d.holds, path)
		d.mu.Unlock()
		close(ch)
	}
}

// observe counts requests and applies holds.
func (d *Daemon) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.requests[r.URL.Path]++
		hold := d.holds[r.URL.Path]
		d.mu.Unlock()
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (d *Daemon) registerResources(mux *http.ServeMux) {
	mux.HandleFunc("GET /networks", d.listNetworks)
	mux.HandleFunc("GET /networks/{id}", d.inspectNetwork)
	mux.HandleFunc("GET /volumes", d.listVolumes)
	mux.HandleFunc("GET /volumes/{name}", d.inspectVolume)
	mux.HandleFunc("GET /images/json", d.listImages)
	mux.HandleFunc("GET /images/{id}/json", d.inspectImage)
	mux.HandleFunc("GET /system/df", d.diskUsage)
}

func (d *Daemon) listNetworks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, collect(d, d.networks, networkJSON))
}

func (d *Daemon) inspectNetwork(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d.mu.Lock()
	n, found := d.networks[id]
	members := map[string]any{}
	for _, c := range d.containers {
		for _, e := range c.Networks {
			if e.NetworkID == id {
				members[c.ID] = map[string]any{
					"Name":        c.Name,
					"MacAddress":  e.MAC,
					"IPv4Address": e.IPv4,
					"IPv6Address": e.IPv6,
				}
			}
		}
	}
	d.mu.Unlock()
	if !found {
		notFound(w, "network %s not found", id)
		return
	}
	out := networkJSON(n)
	out["Containers"] = members
	writeJSON(w, http.StatusOK, out)
}

func (d *Daemon) listVolumes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"Volumes":  collect(d, d.volumes, volumeJSON),
		"Warnings": nil,
	})
}

func (d *Daemon) inspectVolume(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	d.mu.Lock()
	v, found := d.volumes[name]
	d.mu.Unlock()
	if !found {
		notFound(w, "get %s: no such volume", name)
		return
	}
	writeJSON(w, http.StatusOK, volumeJSON(v))
}

func (d *Daemon) listImages(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, collect(d, d.images, func(i Image) map[string]any {
		return map[string]any{
			"Id":       i.ID,
			"RepoTags": i.Tags,
			"Size":     i.Size,
			"Created":  i.Created.Unix(),
		}
	}))
}

// inspectImage finds an image by ID or tag.
func (d *Daemon) inspectImage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d.mu.Lock()
	img, found := d.images[id]
	if !found {
		for _, i := range d.images {
			if slices.Contains(i.Tags, id) {
				img, found = i, true
			}
		}
	}
	d.mu.Unlock()
	if !found {
		notFound(w, "No such image: %s", id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"Id":       img.ID,
		"RepoTags": img.Tags,
		"Size":     img.Size,
		"Created":  img.Created.Format(time.RFC3339Nano),
	})
}

// diskUsage answers like a daemon with API 1.52: volumes are listed in
// VolumeUsage if verbose is set and in the older Volumes field otherwise.
// Only volumes are reported.
func (d *Daemon) diskUsage(w http.ResponseWriter, r *http.Request) {
	items := collect(d, d.volumes, func(v Volume) map[string]any {
		out := volumeJSON(v)
		out["UsageData"] = map[string]any{"Size": v.Size, "RefCount": 1}
		return out
	})
	if verbose, _ := strconv.ParseBool(r.URL.Query().Get("verbose")); verbose {
		writeJSON(w, http.StatusOK, map[string]any{"VolumeUsage": map[string]any{"Items": items}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"Volumes": items})
}

// collect renders the values of one of d's maps, ordered by key.
func collect[T any](d *Daemon, m map[string]T, render func(T) map[string]any) []map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]map[string]any, len(keys))
	for i, k := range keys {
		out[i] = render(m[k])
	}
	return out
}

func networkJSON(n Network) map[string]any {
	var config []map[string]any // null without subnets, like the daemon's
	for _, s := range n.Subnets {
		config = append(config, map[string]any{"Subnet": s.CIDR, "Gateway": s.Gateway})
	}
	return map[string]any{
		"Id":       n.ID,
		"Name":     n.Name,
		"Driver":   n.Driver,
		"Scope":    n.Scope,
		"Internal": n.Internal,
		"Created":  n.Created.Format(time.RFC3339Nano),
		"Options":  n.Options,
		"Labels":   n.Labels,
		"IPAM":     map[string]any{"Driver": "default", "Config": config},
	}
}

func volumeJSON(v Volume) map[string]any {
	return map[string]any{
		"Name":       v.Name,
		"Driver":     v.Driver,
		"Mountpoint": v.Mountpoint,
		"Scope":      v.Scope,
		"Labels":     v.Labels,
		"CreatedAt":  v.Created.Format(time.RFC3339),
	}
}

// portsJSON returns Config.ExposedPorts and NetworkSettings.Ports.
func portsJSON(ports []Port) (exposed map[string]any, bindings map[string][]map[string]any) {
	exposed = map[string]any{}
	bindings = map[string][]map[string]any{}
	for _, p := range ports {
		key := fmt.Sprintf("%d/%s", p.ContainerPort, p.Proto)
		exposed[key] = struct{}{}
		if p.HostPort == 0 {
			bindings[key] = bindings[key] // null unless also published
			continue
		}
		bindings[key] = append(bindings[key], map[string]any{
			"HostIp":   p.HostIP,
			"HostPort": strconv.Itoa(p.HostPort),
		})
	}
	return exposed, bindings
}

func endpointsJSON(eps []Endpoint) map[string]any {
	out := map[string]any{}
	for _, e := range eps {
		out[e.NetworkName] = map[string]any{
			"NetworkID":         e.NetworkID,
			"IPAddress":         e.IPv4,
			"GlobalIPv6Address": e.IPv6,
			"MacAddress":        e.MAC,
			"Aliases":           e.Aliases,
		}
	}
	return out
}

func notFound(w http.ResponseWriter, format string, args ...any) {
	writeJSON(w, http.StatusNotFound, map[string]string{"message": fmt.Sprintf(format, args...)})
}
