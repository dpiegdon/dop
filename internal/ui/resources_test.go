package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/table"
)

const (
	frontID = "f0f0f0f0f0f0aaaa"
	oldWeb  = "sha256:01d01d01d01daaaa"
	newWeb  = "sha256:4e34e34e34e3aaaa"
	pgImage = "sha256:b0b0b0b0b0b0aaaa"
)

func resourceSnapshot() SnapshotMsg {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	project := func(service string) map[string]string {
		l := map[string]string{docker.LabelProject: "shop"}
		if service != "" {
			l[docker.LabelService] = service
		}
		return l
	}
	web := &docker.Container{
		ID: "aaaaaaaaaaaa1111", Name: "shop-web-1", Image: "shop/web", ImageID: oldWeb,
		Labels: project("web"), State: "running", Health: "healthy", StartedAt: now.Add(-time.Hour),
		RestartCount: 3, RestartPolicy: "always", Command: "serve --all",
		Env: []string{"TOKEN=hunter2", "MODE=prod"},
		Ports: []docker.Port{
			{ContainerPort: 80, Proto: "tcp", HostIP: "0.0.0.0", HostPort: 8080},
			{ContainerPort: 9000, Proto: "tcp"},
		},
		Mounts: []docker.Mount{
			{Type: "bind", Source: "/etc/web", Destination: "/conf"},
			{Type: "volume", Name: "shop_data", Destination: "/data", RW: true},
		},
		Networks: []docker.Endpoint{{NetworkID: frontID, NetworkName: "shop_front", IPv4: "10.0.0.2", MAC: "02:42:0a:00:00:02", Aliases: []string{"web", "www"}}},
		CPULimit: 1.5, MemLimit: 512 << 20,
	}
	db := &docker.Container{
		ID: "bbbbbbbbbbbb2222", Name: "shop-db-1", Image: "postgres:16", ImageID: pgImage,
		Labels: project("db"), State: "exited", ExitCode: 137,
		Mounts:   []docker.Mount{{Type: "volume", Name: "shop_data", Destination: "/pg"}},
		Networks: []docker.Endpoint{{NetworkID: frontID, NetworkName: "shop_front", IPv4: "10.0.0.3"}},
	}
	return SnapshotMsg{
		Time:    now,
		Entries: []table.Entry{{C: web}, {C: db}},
		Networks: []*docker.Network{
			{ID: "bbbb", Name: "bridge", Driver: "bridge"},
			{ID: frontID, Name: "shop_front", Driver: "bridge", Scope: "local", Labels: project(""), Internal: true,
				Subnets: []docker.Subnet{{CIDR: "10.0.0.0/24", Gateway: "10.0.0.1"}}},
		},
		Volumes: []*docker.Volume{
			{Name: "scratch", Driver: "local", Size: 1 << 20},
			{Name: "shop_data", Driver: "local", Mountpoint: "/var/lib/shop_data", Labels: project(""), Size: -1},
		},
		Images: []*docker.Image{
			{ID: pgImage, Tags: []string{"postgres:16"}, Size: 400 << 20, Created: now.Add(-72 * time.Hour)},
			{ID: newWeb, Tags: []string{"shop/web:latest"}, Size: 20 << 20, Created: now.Add(-time.Hour)},
			{ID: oldWeb, Size: 10 << 20},
		},
		IfRates: map[string]sample.IfRate{"br-f0f0f0f0f0f0": {Rx: 2048, Tx: 100}},
	}
}

func openResources(deps Deps, width int, keys ...string) Model {
	m := send(New(table.Options{}, deps), tea.WindowSizeMsg{Width: width, Height: 50}, resourceSnapshot())
	for _, k := range keys {
		m = send(m, key(k))
	}
	return m
}

func wantView(t *testing.T, m Model, want ...string) {
	t.Helper()
	view := stripANSI(m.View())
	for _, w := range want {
		if !strings.Contains(view, w) {
			t.Errorf("view lacks %q:\n%s", w, view)
		}
	}
}

func rejectView(t *testing.T, m Model, reject ...string) {
	t.Helper()
	view := stripANSI(m.View())
	for _, r := range reject {
		if strings.Contains(view, r) {
			t.Errorf("view should not have %q:\n%s", r, view)
		}
	}
}

func TestSwitchingViews(t *testing.T) {
	refreshed := 0
	m := openResources(Deps{RefreshVolumeSizes: func() { refreshed++ }}, 140)
	for _, step := range []struct{ key, want string }{
		{"2", "[2 networks]"}, {"3", "[3 volumes]"}, {"4", "[4 images]"}, {"1", "[1 containers]"},
	} {
		m = send(m, key(step.key))
		wantView(t, m, step.want)
	}
	for _, want := range []string{"[2 networks]", "[3 volumes]", "[4 images]", "[1 containers]"} {
		m = send(m, tea.KeyMsg{Type: tea.KeyTab})
		wantView(t, m, want)
	}
	if refreshed != 2 {
		t.Errorf("volume sizes requested %d times, want once per visit (2)", refreshed)
	}
}

func TestResourceLists(t *testing.T) {
	wantView(t, openResources(Deps{}, 140, "2"),
		"2 networks", "TRAFFIC rx/tx", "▼ shop", "└ shop_front", "10.0.0.0/24", "10.0.0.1", "internal", "2.0K/100", "(standalone)")
	wantView(t, openResources(Deps{}, 140, "3"),
		"2 volumes (1 unused)   1.0M", "USED BY", "└ shop_data", "…", "└ scratch", "unused")
	wantView(t, openResources(Deps{}, 140, "4"),
		"3 images (1 unused, 1 dangling)", "postgres:16", "b0b0b0b0b0b0", "400M", "3d", "1 outdated", "<none>", "dangling")
}

func TestResourceFoldAndFilter(t *testing.T) {
	m := openResources(Deps{}, 140, "2", "down", "down", " ") // fold from a member
	wantView(t, m, "▶ shop")
	rejectView(t, m, "shop_front")
	if got := m.top().(*resources).list.key; got != "g:shop" {
		t.Errorf("cursor on %q after folding, want the group", got)
	}
	m = send(m, key("i")) // a group has no details
	if len(m.stack) != 0 {
		t.Fatal("i on a group should not open anything")
	}
	m = send(m, key("enter"))
	wantView(t, m, "▼ shop", "shop_front")

	m = send(m, key("/"), key("BRIDGE"), key("enter"))
	wantView(t, m, "filter: BRIDGE", "shop_front", "(standalone)")
	m = send(m, key("esc"), key("/"), key("shop"))
	wantView(t, m, "shop_front")
	rejectView(t, m, "(standalone)")
}

func TestResourceEnterOpensDetail(t *testing.T) {
	for _, tt := range []struct {
		keys []string
		want string
	}{
		{[]string{"2", "down", "down", "enter"}, "dop  network: shop_front"},
		{[]string{"3", "down", "down", "i"}, "dop  volume: shop_data"},
		{[]string{"4", "down", "enter"}, "dop  image: postgres:16"},
		{[]string{"1", "down", "down", "i"}, "dop  container: shop-db-1"},
	} {
		m := openResources(Deps{}, 140, tt.keys...)
		wantView(t, m, tt.want)
		if m = send(m, key("esc")); len(m.stack) != 0 {
			t.Errorf("%s: esc should return to the list", tt.want)
		}
	}
}

func TestResourceViewsNarrowAndQuit(t *testing.T) {
	deps := Deps{InspectRaw: func(string, string) ([]byte, error) { return nil, nil }}
	for _, keys := range [][]string{
		{"2"}, {"3"}, {"4"},
		{"1", "down", "down", "i"}, {"1", "down", "down", "down", "i"}, {"2", "down", "down", "i"}, {"3", "down", "down", "i"},
		{"4", "down", "i"}, {"4", "down", "down", "i"}, {"4", "down", "i", "I"},
	} {
		m := openResources(deps, 60, keys...)
		for i, line := range strings.Split(stripANSI(m.View()), "\n") {
			if n := len([]rune(line)); n > 60 {
				t.Errorf("%v: line %d is %d cells wide", keys, i, n)
			}
		}
		// q walks back one screen at a time and quits from the top level.
		for len(m.stack) > 0 {
			depth := len(m.stack)
			if m = send(m, key("q")); len(m.stack) != depth-1 {
				t.Fatalf("%v: q should go back one screen", keys)
			}
		}
		_, cmd := m.Update(key("q"))
		if cmd == nil {
			t.Errorf("%v: q should quit at the top level", keys)
			continue
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Errorf("%v: q should produce a quit message", keys)
		}
	}
}
