package table

import (
	"strings"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
)

const netID = "0123456789abcdef0123456789abcdef"

func inProject(name string) map[string]string {
	return map[string]string{docker.LabelProject: name}
}

func resourceSnapshot() Snapshot {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	web := &docker.Container{
		ID: "web", Image: "shop/web", ImageID: "sha256:old",
		Networks: []docker.Endpoint{{NetworkID: netID}, {NetworkID: "back"}},
		Mounts: []docker.Mount{
			{Type: "volume", Name: "shop_data", Destination: "/a"},
			{Type: "volume", Name: "shop_data", Destination: "/b"},
			{Type: "bind", Name: "scratch", Source: "/scratch", Destination: "/c"},
		},
	}
	db := &docker.Container{
		ID: "db", Image: "postgres:16", ImageID: "sha256:pg",
		Networks: []docker.Endpoint{{NetworkID: netID}},
		Mounts:   []docker.Mount{{Type: "volume", Name: "shop_data", Destination: "/a"}},
	}
	return Snapshot{
		Time:    now,
		Entries: []Entry{{C: web}, {C: db}},
		Networks: []*docker.Network{
			{ID: "host", Name: "host", Driver: "host"},
			{ID: "ffff", Name: "bridge", Driver: "bridge", Subnets: []docker.Subnet{{CIDR: "172.17.0.0/16", Gateway: "172.17.0.1"}}},
			{ID: netID, Name: "shop_front", Driver: "bridge", Labels: inProject("shop"),
				Subnets: []docker.Subnet{{CIDR: "10.0.0.0/24", Gateway: "10.0.0.1"}, {CIDR: "fd00::/64"}}},
			{ID: "back", Name: "shop_back", Driver: "overlay", Labels: inProject("shop"), Internal: true},
			{ID: "mon", Name: "mon_default", Driver: "bridge", Labels: inProject("mon")},
		},
		Volumes: []*docker.Volume{
			{Name: "scratch", Driver: "local", Size: 1 << 20},
			{Name: "shop_data", Driver: "local", Labels: inProject("shop"), Size: 3 << 20},
			{Name: "shop_cache", Driver: "nfs", Labels: inProject("shop"), Size: -1},
		},
		Images: []*docker.Image{
			{ID: "sha256:old", Size: 2 << 20, Created: now.Add(-72 * time.Hour)},
			{ID: "sha256:new0123456789abcdef", Tags: []string{"shop/web:latest", "shop/web:2"}, Size: 1 << 20, Created: now.Add(-time.Hour)},
			{ID: "sha256:pg", Tags: []string{"postgres:16"}},
			{ID: "sha256:idle", Tags: []string{"alpine:3"}, Created: time.Unix(0, 0)},
		},
		IfRates: map[string]sample.IfRate{
			"docker0":         {Rx: 10, Tx: 20},
			"br-0123456789ab": {Rx: 2048, Tx: 0},
		},
	}
}

// drawing joins the plain text of each row's non-empty cells.
func drawing(rows []ResourceRow) []string {
	var out []string
	for _, r := range rows {
		var cells []string
		for _, c := range r.Cells {
			if s := c.plain(); s != "" {
				cells = append(cells, s)
			}
		}
		out = append(out, strings.Join(cells, "|"))
	}
	return out
}

func checkRows(t *testing.T, rows []ResourceRow, want ...string) {
	t.Helper()
	got := strings.Join(drawing(rows), "\n")
	if w := strings.Join(want, "\n"); got != w {
		t.Errorf("got\n%s\nwant\n%s", got, w)
	}
}

func TestNetworkRows(t *testing.T) {
	snap := resourceSnapshot()
	rows := NetworkRows(snap, "", nil)
	checkRows(t, rows,
		"▼ mon",
		"  └ mon_default|bridge|0",
		"▼ shop",
		"  ├ shop_back|overlay|internal|1",
		"  └ shop_front|bridge|10.0.0.0/24 +1|10.0.0.1|2|2.0K/0",
		"▼ (standalone)",
		"  ├ bridge|bridge|172.17.0.0/16|172.17.0.1|0|10/20",
		"  └ host|host|0",
	)
	if g := rows[2]; g.Key != "g:shop" || g.Group != "shop" || g.ID != "" {
		t.Errorf("group row %+v", g)
	}
	if n := rows[4]; n.Key != "n:"+netID || n.Group != "shop" || n.ID != netID {
		t.Errorf("network row %+v", n)
	}
	checkRows(t, NetworkRows(snap, "", map[string]bool{"shop": true, StandaloneKey: true}),
		"▼ mon", "  └ mon_default|bridge|0", "▶ shop", "▶ (standalone)")
	checkRows(t, NetworkRows(snap, "OVERL", nil), "▼ shop", "  └ shop_back|overlay|internal|1")
	checkRows(t, NetworkRows(snap, "Mon", nil), "▼ mon", "  └ mon_default|bridge|0")
	checkRows(t, NetworkRows(snap, "nothing", nil))
}

func TestNetworkInterface(t *testing.T) {
	for _, tt := range []struct {
		n    docker.Network
		want string
	}{
		{docker.Network{ID: netID, Name: "x", Driver: "bridge"}, "br-0123456789ab"},
		{docker.Network{ID: netID, Name: "bridge", Driver: "bridge"}, "docker0"},
		{docker.Network{ID: netID, Name: "x", Driver: "overlay"}, ""},
		{docker.Network{ID: netID, Name: "x", Driver: "bridge", Options: map[string]string{bridgeNameOption: "shop0"}}, "shop0"},
		{docker.Network{ID: netID, Name: "bridge", Driver: "bridge", Options: map[string]string{bridgeNameOption: "lan0"}}, "lan0"},
		{docker.Network{ID: netID, Name: "x", Driver: "bridge", Options: map[string]string{"other": "y"}}, "br-0123456789ab"},
		{docker.Network{ID: netID, Name: "x", Driver: "overlay", Options: map[string]string{bridgeNameOption: "shop0"}}, ""},
	} {
		if got := NetworkInterface(&tt.n); got != tt.want {
			t.Errorf("%s/%s: got %q, want %q", tt.n.Driver, tt.n.Name, got, tt.want)
		}
	}
}

func TestVolumeRows(t *testing.T) {
	snap := resourceSnapshot()
	// web mounts shop_data twice but counts once; a bind mount is no use of
	// the volume that happens to have its name.
	checkRows(t, VolumeRows(snap, "", nil),
		"▼ shop",
		"  ├ shop_cache|nfs|…|0|unused",
		"  └ shop_data|local|3.0M|2",
		"▼ (standalone)",
		"  └ scratch|local|1.0M|0|unused",
	)
	checkRows(t, VolumeRows(snap, "NFS", nil), "▼ shop", "  └ shop_cache|nfs|…|0|unused")
	if got, want := VolumeSummary(snap), "3 volumes (2 unused)   4.0M"; got != want {
		t.Errorf("summary %q, want %q", got, want)
	}
}

func TestImageRows(t *testing.T) {
	snap := resourceSnapshot()
	rows := ImageRows(snap, "")
	checkRows(t, rows,
		"alpine:3|idle|0|0|unused",
		"postgres:16|pg|0|1",
		"shop/web:latest +1|new012345678|1.0M|1h|0|1 outdated",
		"<none>|old|2.0M|3d|1|dangling",
	)
	if st := rows[2].Cells[5][0].Style; st != Warn {
		t.Errorf("outdated style %v, want Warn", st)
	}
	if st := rows[3].Cells[0][0].Style; st != Dim {
		t.Errorf("dangling name style %v, want Dim", st)
	}
	checkRows(t, ImageRows(snap, "WEB:2"), "shop/web:latest +1|new012345678|1.0M|1h|0|1 outdated")
	if got, want := ImageSummary(snap), "4 images (2 unused, 1 dangling)"; got != want {
		t.Errorf("summary %q, want %q", got, want)
	}
}

func TestOutdated(t *testing.T) {
	img := &docker.Image{ID: "sha256:new", Tags: []string{"app:latest", "app:1", "reg:5000/app:latest"}}
	for _, tt := range []struct {
		ref, imageID string
		want         bool
	}{
		{"app", "sha256:old", true},
		{"app:latest", "sha256:old", true},
		{"app:1", "sha256:old", true},
		{"reg:5000/app", "sha256:old", true},
		{"app", "sha256:new", false},
		{"app:2", "sha256:old", false},
		{"app@sha256:0123", "sha256:old", false},
		{"app:1@sha256:0123", "sha256:old", false},
		{"sha256:old", "sha256:old", false},
		{"app", "", false},
	} {
		if got := Outdated(&docker.Container{Image: tt.ref, ImageID: tt.imageID}, img); got != tt.want {
			t.Errorf("%s running %q: got %v, want %v", tt.ref, tt.imageID, got, tt.want)
		}
	}
}

func TestOutdatedFamiliarNames(t *testing.T) {
	for _, tt := range []struct {
		ref, tag string
		want     bool
	}{
		{"docker.io/library/nginx", "nginx:latest", true},
		{"index.docker.io/library/nginx:1", "nginx:1", true},
		{"docker.io/nginx", "nginx:latest", true},
		{"library/nginx:1.27", "nginx:1.27", true},
		{"nginx:1.27", "docker.io/library/nginx:1.27", true},
		{"docker.io/shop/web", "shop/web:latest", true},
		{"library/nginx:1.27", "nginx:latest", false},
		{"docker.io/shop/library/web", "shop/web:latest", false},
		{"library/shop/web", "shop/web:latest", false},
		{"registry.example.com/library/nginx", "nginx:latest", false},
		{"registry.example.com/library/nginx", "registry.example.com/nginx:latest", false},
		{"registry.example.com/library/nginx", "registry.example.com/library/nginx:latest", true},
		{"localhost/library/nginx", "nginx:latest", false},
		{"localhost:5000/app", "localhost:5000/app:latest", true},
		{"localhost:5000/app:2", "localhost:5000/app:2", true},
		{"localhost:5000/app", "app:latest", false},
		{"localhost:5000", "localhost:5000", true}, // name and tag
		{"localhost:5000/library/app", "localhost:5000/app:latest", false},
		{"nginx@sha256:0123", "nginx:latest", false},
		{"docker.io/library/nginx:1@sha256:0123", "nginx:1", false},
		{"nginx@sha256:0123", "nginx@sha256:0123", false},
	} {
		c := &docker.Container{Image: tt.ref, ImageID: "sha256:old"}
		if got := Outdated(c, &docker.Image{ID: "sha256:new", Tags: []string{tt.tag}}); got != tt.want {
			t.Errorf("%s and %s: got %v, want %v", tt.ref, tt.tag, got, tt.want)
		}
	}
}

func TestResourceRowsAreClean(t *testing.T) {
	snap := Snapshot{Volumes: []*docker.Volume{{Name: "a\x1b[31m", Driver: "x\ny"}}}
	checkRows(t, VolumeRows(snap, "", nil), "▼ (standalone)", "  └ a?[31m|x?y|0|0|unused")
}
