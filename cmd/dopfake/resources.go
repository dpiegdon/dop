package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
)

// network is a networkSpec plus its simulated state.
type network struct {
	networkSpec
	ID string
	// Cumulative traffic of the bridge as the host sees it: it receives
	// what the containers transmit. Unlike the containers' counters these
	// survive container restarts.
	Rx, RxPk, Tx, TxPk float64
}

// vol is a volumeSpec plus its simulated state.
type vol struct {
	volumeSpec
	Created time.Time
}

// objectID derives a stable 64 digit ID for a scenario object. Names of
// objects other than containers are prefixed with their kind.
func objectID(name string) string {
	sum := sha256.Sum256([]byte("dopfake/" + name))
	return hex.EncodeToString(sum[:])
}

func mountpoint(volume string) string {
	return "/var/lib/docker/volumes/" + volume + "/_data"
}

// bridge returns the name of the network's host interface, "" if it has none.
func (n *network) bridge() string {
	switch {
	case n.Driver != "bridge":
		return ""
	case n.Name == "bridge":
		return "docker0"
	}
	return "br-" + n.ID[:12]
}

// composeLabels labels a network or volume named PROJECT_KEY; label is the
// one that holds KEY.
func composeLabels(project, label, name string) map[string]string {
	if project == "" {
		return nil
	}
	return map[string]string{docker.LabelProject: project, label: name[len(project)+1:]}
}

func (v *vol) docker() fakedocker.Volume {
	return fakedocker.Volume{
		Name:       v.Name,
		Driver:     "local",
		Mountpoint: mountpoint(v.Name),
		Scope:      "local",
		Labels:     composeLabels(v.Project, "com.docker.compose.volume", v.Name),
		Created:    v.Created,
		Size:       int64(v.Size),
	}
}

func (i imageSpec) id() string {
	return "sha256:" + objectID("image/"+i.Key)
}

func (i imageSpec) docker(now time.Time) fakedocker.Image {
	return fakedocker.Image{
		ID:      i.id(),
		Tags:    i.Tags,
		Size:    i.Size,
		Created: now.Add(-i.Age),
	}
}

// addResources creates the scenario's networks, volumes and images.
func (s *sim) addResources(now time.Time) {
	s.d.SetInfo(hostCPUs, hostMemTotal)
	for _, sp := range networks {
		n := &network{networkSpec: sp, ID: objectID("network/" + sp.Name)}
		s.networks = append(s.networks, n)
		out := fakedocker.Network{
			ID:       n.ID,
			Name:     n.Name,
			Driver:   n.Driver,
			Scope:    "local",
			Internal: n.Internal,
			Labels:   composeLabels(n.Project, "com.docker.compose.network", n.Name),
			Created:  now.Add(-n.Age),
		}
		if n.Subnet != "" {
			out.Subnets = []fakedocker.Subnet{{CIDR: n.Subnet, Gateway: n.Gateway}}
		}
		s.d.SetNetwork(out, "")
	}
	for _, sp := range volumes {
		v := &vol{volumeSpec: sp, Created: now.Add(-sp.Age)}
		s.volumes = append(s.volumes, v)
		s.d.SetVolume(v.docker(), "")
	}
	for _, i := range images {
		s.d.SetImage(i.docker(now), "")
	}
}

// stepResources lets volumes grow by dt seconds and pulls an image once.
func (s *sim) stepResources(now time.Time, dt float64) {
	for _, v := range s.volumes {
		if v.GrowBps > 0 {
			v.Size += v.GrowBps * dt
			s.d.SetVolume(v.docker(), "")
		}
	}
	if !s.pulled && now.Sub(s.start) >= pullAfter {
		s.pulled = true
		// Pull events carry the reference instead of the image ID.
		ref := pulledImage.Tags[0]
		s.d.EmitEvent("image", "pull", ref, map[string]string{"name": ref})
		s.d.SetImage(pulledImage.docker(now), "tag")
	}
}

// netShare returns the fraction of the container's traffic on its i-th
// network. The shares sum to 1 and decrease with i.
func (c *container) netShare(i int) float64 {
	n := len(c.Nets)
	return float64(n-i) / float64(n*(n+1)/2)
}

// addTraffic splits a container's traffic between the networks it is attached
// to.
func (s *sim) addTraffic(c *container, rx, tx, rxPk, txPk float64) {
	for i, a := range c.Nets {
		n := s.network(a.Network)
		f := c.netShare(i)
		n.Rx += tx * f
		n.RxPk += txPk * f
		n.Tx += rx * f
		n.TxPk += rxPk * f
	}
}

// network finds a network by name. The scenario must define it.
func (s *sim) network(name string) *network {
	for _, n := range s.networks {
		if n.Name == name {
			return n
		}
	}
	panic("scenario has no network " + name)
}

// emitNetworks emits a network event for each of the container's networks.
func (s *sim) emitNetworks(c *container, action string) {
	for _, a := range c.Nets {
		n := s.network(a.Network)
		s.d.EmitEvent("network", action, n.ID, map[string]string{
			"container": c.ID, "name": n.Name, "type": n.Driver,
		})
	}
}

// imageID returns the ID of the image the container runs.
func (c *container) imageID() string {
	for _, i := range images {
		if i.Key == c.ImageKey || c.ImageKey == "" && slices.Contains(i.Tags, c.Image) {
			return i.id()
		}
	}
	panic("scenario has no image for " + c.Name)
}

// endpoints returns the container's network attachments. Like the daemon, it
// lists those of a stopped container without addresses.
func (c *container) endpoints() []fakedocker.Endpoint {
	var eps []fakedocker.Endpoint
	for _, a := range c.Nets {
		ep := fakedocker.Endpoint{NetworkID: objectID("network/" + a.Network), NetworkName: a.Network}
		if c.Service != "" {
			ep.Aliases = []string{c.Name, c.Service}
		}
		if c.State == "running" {
			ep.IPv4 = a.IP
			ip := netip.MustParseAddr(a.IP).As4()
			ep.MAC = fmt.Sprintf("02:42:%02x:%02x:%02x:%02x", ip[0], ip[1], ip[2], ip[3])
		}
		eps = append(eps, ep)
	}
	return eps
}
