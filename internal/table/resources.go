package table

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
)

// ResourceRow is one line of the network, volume or image list.
type ResourceRow struct {
	// Key identifies the row across snapshots: "g:<group key>",
	// "n:<network ID>", "v:<volume name>" or "i:<image ID>".
	Key string
	// Group is the key of the group this row is or belongs to; "" in the
	// image list, which is not grouped.
	Group string
	// ID identifies the object to the daemon; "" for group rows.
	ID    string
	Cells []Cell
}

// ResourceSort selects what networks, volumes and images are ordered by.
type ResourceSort int

// Resource sort keys. Each list supports those in its NetworkKeys,
// VolumeKeys or ImageKeys.
const (
	ResourceName ResourceSort = iota
	ResourceContainers
	ResourceTraffic
	ResourceSize
	ResourceAge
)

// Ascending reports whether the natural order of k is ascending.
func (k ResourceSort) Ascending() bool { return k == ResourceName || k == ResourceAge }

// ResourceKey is a sort key as one of the lists shows it.
type ResourceKey struct {
	Sort  ResourceSort
	Name  string
	Title string // of the column it sorts by
}

// NetworkKeys returns the sort keys of the network list in the order the UI
// cycles through them, the default first.
func NetworkKeys() []ResourceKey {
	return []ResourceKey{
		{ResourceName, "name", "NAME"},
		{ResourceContainers, "containers", "CTRS"},
		{ResourceTraffic, "traffic", trafficTitle},
	}
}

// VolumeKeys returns the sort keys of the volume list; see NetworkKeys.
func VolumeKeys() []ResourceKey {
	return []ResourceKey{
		{ResourceName, "name", "NAME"},
		{ResourceSize, "size", "SIZE"},
		{ResourceContainers, "used by", "USED BY"},
	}
}

// ImageKeys returns the sort keys of the image list; see NetworkKeys.
func ImageKeys() []ResourceKey {
	return []ResourceKey{
		{ResourceName, "name", "IMAGE"},
		{ResourceSize, "size", "SIZE"},
		{ResourceAge, "age", "AGE"},
		{ResourceContainers, "containers", "CTRS"},
	}
}

// ResourceOptions control how the rows of a resource list are built.
type ResourceOptions struct {
	Sort ResourceSort
	// Reverse flips the natural order. Items whose value is unknown, and
	// untagged images when sorting by name, stay last.
	Reverse bool
	// Filter is a case-insensitive substring of a network's or volume's
	// name, driver or project, or of any tag of an image.
	Filter     string
	UnusedOnly bool            // volumes and images: hide those containers use
	Collapsed  map[string]bool // group keys whose members are hidden
	// Totals selects rates or totals for the traffic of networks, shown
	// and sorted by.
	Totals Totals
}

const trafficTitle = "TRAFFIC rx/tx"

// NetworkCols returns the columns of the network list; they are the same in
// every mode.
func NetworkCols() []Col {
	return []Col{
		{Title: "NAME", Width: 16, Flex: true},
		{Title: "DRIVER", Width: 8},
		{Title: "SUBNET", Width: 18},
		{Title: "GATEWAY", Width: 15, Prio: 3},
		{Title: "FLAGS", Width: 8, Prio: 4},
		{Title: "CTRS", Width: 5, Right: true},
		{Title: trafficTitle, Width: 14, Right: true, Prio: 2},
	}
}

// VolumeCols returns the columns of the volume list.
func VolumeCols() []Col {
	return []Col{
		{Title: "NAME", Width: 16, Flex: true},
		{Title: "DRIVER", Width: 8},
		{Title: "SIZE", Width: 7, Right: true},
		{Title: "USED BY", Width: 8, Right: true},
		{Title: "STATUS", Width: 8, Prio: 2},
	}
}

// ImageCols returns the columns of the image list.
func ImageCols() []Col {
	return []Col{
		{Title: "IMAGE", Width: 20, Flex: true},
		{Title: "ID", Width: 12},
		{Title: "SIZE", Width: 7, Right: true},
		{Title: "AGE", Width: 5, Right: true},
		{Title: "CTRS", Width: 5, Right: true},
		{Title: "STATUS", Width: 16, Prio: 2},
	}
}

// NetworkRows returns the network list grouped by compose project.
func NetworkRows(snap Snapshot, opts ResourceOptions) []ResourceRow {
	attached := map[string]int{}
	for _, e := range snap.Entries {
		for _, ep := range e.C.Networks {
			attached[ep.NetworkID]++
		}
	}
	var items []resource
	for _, n := range snap.Networks {
		if !contains(opts.Filter, n.Name, n.Driver, n.Project()) {
			continue
		}
		var subnet, gateway, flags, traffic string
		if len(n.Subnets) > 0 {
			subnet, gateway = n.Subnets[0].CIDR, n.Subnets[0].Gateway
			subnet += more(len(n.Subnets))
		}
		if n.Internal {
			flags = "internal"
		}
		sum := -1.0
		name := NetworkInterface(n)
		if r, ok := snap.IfRates[name]; ok {
			if rx, tx, ok := opts.Totals.traffic(IfaceKey(name), r); ok {
				traffic = Bytes(rx) + "/" + Bytes(tx)
				sum = rx + tx
			}
		}
		items = append(items, resource{
			key: "n:" + n.ID, id: n.ID, project: n.Project(), name: n.Name,
			users: attached[n.ID], traffic: sum,
			cells: []Cell{
				Text(n.Driver), Text(subnet), Text(gateway), Text(flags),
				Text(fmt.Sprint(attached[n.ID])), Text(traffic),
			},
		})
	}
	return group(items, opts)
}

// VolumeRows returns the volume list grouped by compose project.
func VolumeRows(snap Snapshot, opts ResourceOptions) []ResourceRow {
	users := volumeUsers(snap)
	var items []resource
	for _, v := range snap.Volumes {
		if opts.UnusedOnly && users[v.Name] > 0 || !contains(opts.Filter, v.Name, v.Driver, v.Project()) {
			continue
		}
		size := "…"
		if v.Size >= 0 {
			size = Bytes(float64(v.Size))
		}
		var status Cell
		if users[v.Name] == 0 {
			status = Styled("unused", Dim)
		}
		items = append(items, resource{
			key: "v:" + v.Name, id: v.Name, project: v.Project(), name: v.Name,
			users: users[v.Name], size: v.Size,
			cells: []Cell{Text(v.Driver), Text(size), Text(fmt.Sprint(users[v.Name])), status},
		})
	}
	return group(items, opts)
}

// ImageRows returns the image list. The name of an image is its first tag.
func ImageRows(snap Snapshot, opts ResourceOptions) []ResourceRow {
	users := imageUsers(snap)
	var items []resource
	for _, img := range snap.Images {
		if opts.UnusedOnly && users[img.ID] > 0 || !contains(opts.Filter, img.Tags...) {
			continue
		}
		name, cell := "", Styled("<none>", Dim)
		if !img.Dangling() {
			name = img.Tags[0]
			cell = Text(name + more(len(img.Tags)))
		}
		items = append(items, resource{
			key: "i:" + img.ID, id: img.ID, name: name,
			users: users[img.ID], size: img.Size, created: img.Created,
			cells: []Cell{
				cell, Text(ShortID(img.ID)), Text(Bytes(float64(img.Size))), Text(age(snap.Time, img.Created)),
				Text(fmt.Sprint(users[img.ID])), imageStatus(snap, img, users[img.ID]),
			},
		})
	}
	sortResources(items, opts)
	rows := make([]ResourceRow, 0, len(items))
	for _, it := range items {
		rows = append(rows, ResourceRow{Key: it.key, ID: it.id, Cells: cleanCells(it.cells)})
	}
	return rows
}

func imageStatus(snap Snapshot, img *docker.Image, users int) Cell {
	if img.Dangling() {
		return Styled("dangling", Dim)
	}
	outdated := 0
	for _, e := range snap.Entries {
		if Outdated(e.C, img) {
			outdated++
		}
	}
	switch {
	case outdated > 0:
		return Styled(fmt.Sprintf("%d outdated", outdated), Warn)
	case users == 0:
		return Styled("unused", Dim)
	}
	return nil
}

// NetworkSummary describes all networks of snap in a few words.
func NetworkSummary(snap Snapshot) string {
	return fmt.Sprintf("%d networks", len(snap.Networks))
}

// VolumeSummary counts the volumes of snap and adds up their known sizes.
func VolumeSummary(snap Snapshot) string {
	users := volumeUsers(snap)
	unused := 0
	var total int64
	for _, v := range snap.Volumes {
		if users[v.Name] == 0 {
			unused++
		}
		total += max(v.Size, 0)
	}
	return fmt.Sprintf("%d volumes (%d unused)   %s", len(snap.Volumes), unused, Bytes(float64(total)))
}

// ImageSummary counts the images of snap.
func ImageSummary(snap Snapshot) string {
	users := imageUsers(snap)
	unused, dangling := 0, 0
	for _, img := range snap.Images {
		if users[img.ID] == 0 {
			unused++
		}
		if img.Dangling() {
			dangling++
		}
	}
	return fmt.Sprintf("%d images (%d unused, %d dangling)", len(snap.Images), unused, dangling)
}

// bridgeNameOption is the driver option that names a bridge network's host
// interface.
const bridgeNameOption = "com.docker.network.bridge.name"

// NetworkInterface returns the name of the host interface a bridge network's
// traffic passes through, or "" for other drivers.
func NetworkInterface(n *docker.Network) string {
	switch {
	case n.Driver != "bridge":
		return ""
	case n.Options[bridgeNameOption] != "":
		return n.Options[bridgeNameOption]
	case n.Name == "bridge":
		return "docker0"
	}
	return "br-" + ShortID(n.ID)
}

// ShortID abbreviates an object ID to the 12 digits Docker's tools show.
func ShortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	return id[:min(len(id), 12)]
}

// Outdated reports whether c was created from a tag that now belongs to img
// while c still runs a different image.
func Outdated(c *docker.Container, img *docker.Image) bool {
	if c.ImageID == "" || c.ImageID == img.ID {
		return false
	}
	ref := familiarTag(c.Image)
	return ref != "" && slices.ContainsFunc(img.Tags, func(tag string) bool { return familiarTag(tag) == ref })
}

// familiarTag returns an image reference in Docker's short form: without the
// default registry and its "library/" namespace, and with the tag, "latest"
// if ref has none. It returns "" for a reference with a digest.
func familiarTag(ref string) string {
	if strings.Contains(ref, "@") {
		return ""
	}
	host, rest, ok := strings.Cut(ref, "/")
	switch {
	case !ok:
	case host == "docker.io" || host == "index.docker.io":
		ref = trimLibrary(rest)
	case host != "localhost" && !strings.ContainsAny(host, ".:"):
		ref = trimLibrary(ref)
	}
	// A colon before the last slash belongs to a registry's port.
	if !strings.Contains(ref[strings.LastIndexByte(ref, '/')+1:], ":") {
		ref += ":latest"
	}
	return ref
}

// trimLibrary removes the namespace of official images, which holds only
// single-component names.
func trimLibrary(name string) string {
	if short, ok := strings.CutPrefix(name, "library/"); ok && !strings.Contains(short, "/") {
		return short
	}
	return name
}

// volumeUsers counts the containers mounting each volume.
func volumeUsers(snap Snapshot) map[string]int {
	users := map[string]int{}
	for _, e := range snap.Entries {
		seen := map[string]bool{}
		for _, mount := range e.C.Mounts {
			if mount.Type == "volume" && !seen[mount.Name] {
				seen[mount.Name] = true
				users[mount.Name]++
			}
		}
	}
	return users
}

// imageUsers counts the containers created from each image ID.
func imageUsers(snap Snapshot) map[string]int {
	users := map[string]int{}
	for _, e := range snap.Entries {
		users[e.C.ImageID]++
	}
	return users
}

// resource is a list item before sorting and grouping.
type resource struct {
	key, id, project string
	name             string  // "" for a dangling image
	users            int     // containers using it
	size             int64   // negative if unknown
	traffic          float64 // as shown; negative if unknown
	created          time.Time
	cells            []Cell // for networks and volumes, those after the name
}

// value returns what r is ordered by under every key but ResourceName, and
// whether it is known.
func (r *resource) value(key ResourceSort) (float64, bool) {
	switch key {
	case ResourceContainers:
		return float64(r.users), true
	case ResourceTraffic:
		return r.traffic, r.traffic >= 0
	case ResourceSize:
		return float64(r.size), r.size >= 0
	case ResourceAge:
		return -float64(r.created.UnixMilli()), hasAge(r.created)
	}
	return 0, r.name != ""
}

// sortResources orders items by opts, ties by name.
func sortResources(items []resource, opts ResourceOptions) {
	slices.SortFunc(items, func(a, b resource) int {
		x, xok := a.value(opts.Sort)
		y, yok := b.value(opts.Sort)
		c := 0
		switch {
		case xok != yok:
			return knownFirst(xok)
		case xok && opts.Sort == ResourceName:
			c = cmp.Compare(a.name, b.name)
		case xok:
			c = cmp.Compare(x, y)
		}
		if opts.Sort.Ascending() == opts.Reverse {
			c = -c
		}
		if c == 0 && (a.name == "") != (b.name == "") {
			return knownFirst(a.name != "")
		}
		return cmp.Or(c, cmp.Compare(a.name, b.name), cmp.Compare(a.key, b.key))
	})
}

// knownFirst orders two items of which one is known: a if aKnown, else b.
func knownFirst(aKnown bool) int {
	if aKnown {
		return -1
	}
	return 1
}

// group arranges items below a row for each compose project. Projects are
// sorted by name, items without a project last, and the members of a project
// by opts.
func group(items []resource, opts ResourceOptions) []ResourceRow {
	sortResources(items, opts)
	groups := map[string][]resource{}
	for _, it := range items {
		key := cmp.Or(it.project, StandaloneKey)
		groups[key] = append(groups[key], it)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		if key != StandaloneKey {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	if len(groups[StandaloneKey]) > 0 {
		keys = append(keys, StandaloneKey)
	}

	var rows []ResourceRow
	for _, key := range keys {
		rows = append(rows, ResourceRow{
			Key:   "g:" + key,
			Group: key,
			Cells: cleanCells([]Cell{Styled(foldMarker(opts.Collapsed[key])+GroupName(key), Bold)}),
		})
		if opts.Collapsed[key] {
			continue
		}
		members := groups[key]
		for i, it := range members {
			branch := "  ├ "
			if i == len(members)-1 {
				branch = "  └ "
			}
			rows = append(rows, ResourceRow{
				Key:   it.key,
				Group: key,
				ID:    it.id,
				Cells: cleanCells(append([]Cell{Text(branch + it.name)}, it.cells...)),
			})
		}
	}
	return rows
}

// cleanCells makes the cells' text safe to print, in place.
func cleanCells(cells []Cell) []Cell {
	for _, cell := range cells {
		for i := range cell {
			cell[i].Text = Clean(cell[i].Text)
		}
	}
	return cells
}

// contains reports whether any of the fields has filter as a
// case-insensitive substring; an empty filter matches everything.
func contains(filter string, fields ...string) bool {
	if filter == "" {
		return true
	}
	filter = strings.ToLower(filter)
	return slices.ContainsFunc(fields, func(f string) bool {
		return strings.Contains(strings.ToLower(f), filter)
	})
}

// more returns the "+N" shown behind the first of n values.
func more(n int) string {
	if n < 2 {
		return ""
	}
	return fmt.Sprintf(" +%d", n-1)
}

// age formats the time since t, or returns "" for the Unix epoch, the
// creation time of many reproducible builds, and anything earlier.
func age(now, t time.Time) string {
	if !hasAge(t) {
		return ""
	}
	return Duration(now.Sub(t))
}

func hasAge(t time.Time) bool { return t.Unix() > 0 }
