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
	webID   = "aaaaaaaaaaaa1111"
	dbID    = "bbbbbbbbbbbb2222"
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
		ID: webID, Name: "shop-web-1", Image: "shop/web", ImageID: oldWeb,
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
		ID: dbID, Name: "shop-db-1", Image: "postgres:16", ImageID: pgImage,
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
	return press(m, keys...)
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
	deps := Deps{InspectRaw: func(docker.Kind, string) ([]byte, error) { return nil, nil }}
	for _, keys := range [][]string{
		{"2"}, {"3"}, {"4"},
		{"1", "down", "down", "i"}, {"1", "down", "down", "down", "i"}, {"2", "down", "down", "i"}, {"3", "down", "down", "i"},
		{"4", "down", "i"}, {"4", "down", "down", "i"}, {"4", "down", "i", "I"},
	} {
		m := openResources(deps, 60, keys...)
		wantWidth(t, strings.Join(keys, " "), m, 60)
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

func rs(m Model) *resources { return m.top().(*resources) }

// resourceNames returns the first cell of each row without tree drawing.
func resourceNames(m Model) string {
	var out []string
	for _, r := range rs(m).rows {
		out = append(out, strings.TrimLeft(r.Cells[0][0].Text, " ├└▼▶"))
	}
	return strings.Join(out, ",")
}

// sortSnapshot has two volumes and networks in one project.
func sortSnapshot() SnapshotMsg {
	s := resourceSnapshot()
	labels := map[string]string{docker.LabelProject: "shop"}
	s.Networks = append(s.Networks, &docker.Network{ID: "cccc", Name: "shop_back", Driver: "bridge", Labels: labels})
	s.Volumes = append(s.Volumes, &docker.Volume{Name: "shop_cache", Driver: "local", Labels: labels, Size: 5 << 20},
		&docker.Volume{Name: "shop_tmp", Driver: "local", Labels: labels, Size: 7 << 20})
	return s
}

func titleAndHeader(m Model) (title, header string) {
	lines := strings.Split(stripANSI(m.View()), "\n")
	return lines[0], lines[1]
}

func TestResourceSortKeys(t *testing.T) {
	for _, tt := range []struct {
		view  string
		steps []struct{ key, rows, note, header string }
	}{
		{"2", []struct{ key, rows, note, header string }{
			{"", "shop,shop_back,shop_front,(standalone),bridge", "", "NAME↑"},
			{"r", "shop,shop_front,shop_back,(standalone),bridge", "sort: name↓", "NAME↓"},
			{"r", "shop,shop_back,shop_front,(standalone),bridge", "", "NAME↑"},
			{">", "shop,shop_front,shop_back,(standalone),bridge", "sort: containers↓", "CTRS↓"},
			{".", "shop,shop_front,shop_back,(standalone),bridge", "sort: traffic↓", "TRAFFIC rx/tx↓"},
			{">", "shop,shop_back,shop_front,(standalone),bridge", "", "NAME↑"},
			{"<", "shop,shop_front,shop_back,(standalone),bridge", "sort: traffic↓", "TRAFFIC rx/tx↓"},
		}},
		{"3", []struct{ key, rows, note, header string }{
			{"", "shop,shop_cache,shop_data,shop_tmp,(standalone),scratch", "", "NAME↑"},
			{">", "shop,shop_tmp,shop_cache,shop_data,(standalone),scratch", "sort: size↓", "SIZE↓"},
			{"r", "shop,shop_cache,shop_tmp,shop_data,(standalone),scratch", "sort: size↑", "SIZE↑"},
			{">", "shop,shop_cache,shop_tmp,shop_data,(standalone),scratch", "sort: used by↑", "USED BY↑"},
			{",", "shop,shop_cache,shop_tmp,shop_data,(standalone),scratch", "sort: size↑", "SIZE↑"},
		}},
		{"4", []struct{ key, rows, note, header string }{
			{"", "postgres:16,shop/web:latest,<none>", "", "IMAGE↑"},
			{">", "postgres:16,shop/web:latest,<none>", "sort: size↓", "SIZE↓"},
			{">", "shop/web:latest,postgres:16,<none>", "sort: age↑", "AGE↑"},
			{">", "postgres:16,<none>,shop/web:latest", "sort: containers↓", "CTRS↓"},
		}},
	} {
		m := send(openResources(Deps{}, 140, tt.view), sortSnapshot())
		for _, step := range tt.steps {
			if step.key != "" {
				m = send(m, key(step.key))
			}
			if got := resourceNames(m); got != step.rows {
				t.Errorf("view %s after %q: rows %q, want %q", tt.view, step.key, got, step.rows)
			}
			title, header := titleAndHeader(m)
			if step.note == "" && strings.Contains(title, "sort:") || !strings.Contains(title, step.note) {
				t.Errorf("view %s after %q: title %q, want note %q", tt.view, step.key, title, step.note)
			}
			if !strings.Contains(header, step.header) {
				t.Errorf("view %s after %q: header %q, want %q", tt.view, step.key, header, step.header)
			}
		}
	}
}

func TestResourceSortFollowsTotals(t *testing.T) {
	s := sortSnapshot()
	s.IfRates = map[string]sample.IfRate{
		"br-f0f0f0f0f0f0": {Rx: 9, RxBytes: 100},
		"br-cccc":         {Rx: 1, RxBytes: 500},
	}
	m := send(openResources(Deps{}, 140, "2", "<"), s)
	if got := resourceNames(m); !strings.HasPrefix(got, "shop,shop_front,shop_back") {
		t.Errorf("by rate: %q", got)
	}
	m = send(m, key("a"), key("a"))
	if got := resourceNames(m); !strings.HasPrefix(got, "shop,shop_back,shop_front") {
		t.Errorf("by total: %q", got)
	}
}

func TestResourceUnusedOnly(t *testing.T) {
	for _, tt := range []struct{ view, all, unused string }{
		{"2", "shop,shop_back,shop_front,(standalone),bridge", ""},
		{"3", "shop,shop_cache,shop_data,shop_tmp,(standalone),scratch", "shop,shop_cache,shop_tmp,(standalone),scratch"},
		{"4", "postgres:16,shop/web:latest,<none>", "shop/web:latest"},
	} {
		m := send(openResources(Deps{}, 140, tt.view), sortSnapshot(), key("u"))
		want := tt.unused
		if want == "" {
			want = tt.all
		}
		title, _ := titleAndHeader(m)
		if got := resourceNames(m); got != want || strings.Contains(title, "unused only") != (tt.unused != "") {
			t.Errorf("view %s after u: rows %q, want %q; title %q", tt.view, got, want, title)
		}
		m = send(m, key("u"))
		if title, _ = titleAndHeader(m); resourceNames(m) != tt.all || strings.Contains(title, "unused only") {
			t.Errorf("view %s after a second u: rows %q, title %q", tt.view, resourceNames(m), title)
		}
	}
}

func TestResourceCursorFollowsRowAcrossResort(t *testing.T) {
	m := send(openResources(Deps{}, 140, "3"), sortSnapshot(), key("down"), key("down")) // onto shop_cache
	for _, k := range []string{">", "r", "<"} {
		m = send(m, key(k))
		if r := rs(m).current(); r == nil || r.ID != "shop_cache" {
			t.Errorf("after %q the cursor is on %+v", k, r)
		}
	}
}

func TestResourceTitleFits(t *testing.T) {
	for _, keys := range [][]string{{"2", "<", "a"}, {"3", "<", "u"}, {"4", "<", "u"}} {
		m := send(openResources(Deps{}, 100, keys...), sortSnapshot())
		if title, _ := titleAndHeader(m); strings.Contains(title, "…") {
			t.Errorf("%v: title is cut: %q", keys, title)
		}
	}
}
