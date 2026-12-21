package docker_test

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
)

var created = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// startStore runs a store with the given relist delay and waits for its first
// sync. It adds an exited container named "sentinel".
func startStore(t *testing.T, d *fakedocker.Daemon, c *docker.Client, delay time.Duration) (*docker.Store, context.Context) {
	t.Helper()
	d.Set(fakedocker.Container{ID: "sentinel", Name: "sentinel", State: "exited"}, "")
	s := docker.NewStore(c)
	s.SetRelistDelay(delay)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go s.Run(ctx)
	waitFor(t, "initial sync", func() bool { return len(s.Containers()) > 0 })
	return s, ctx
}

// rawClient returns a client of a daemon with fixed answers by path; other
// paths fail with status 500.
func rawClient(t *testing.T, answers map[string]string) *docker.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := docker.NewClient("tcp://" + srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func check(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

func networkNames(s *docker.Store) string {
	var out []string
	for _, n := range s.Networks() {
		out = append(out, n.Name)
	}
	return strings.Join(out, " ")
}

func volumeSizes(s *docker.Store) string {
	var out []string
	for _, v := range s.Volumes() {
		out = append(out, fmt.Sprintf("%s:%d", v.Name, v.Size))
	}
	return strings.Join(out, " ")
}

func imageNames(s *docker.Store) string {
	var out []string
	for _, i := range s.Images() {
		if i.Dangling() {
			out = append(out, i.ID)
		} else {
			out = append(out, i.Tags[0])
		}
	}
	return strings.Join(out, " ")
}

func TestInspectDetails(t *testing.T) {
	d, c := startFake(t)
	d.Set(fakedocker.Container{
		ID: "abc", Name: "web", ImageID: "sha256:123", Path: "nginx", Args: []string{"-g", "daemon off;"},
		Env: []string{"A=1", "B=2"},
		Ports: []fakedocker.Port{
			{ContainerPort: 443, Proto: "tcp"},
			{ContainerPort: 80, Proto: "udp"},
			{ContainerPort: 80, Proto: "tcp", HostIP: "::", HostPort: 8080},
			{ContainerPort: 80, Proto: "tcp", HostIP: "0.0.0.0", HostPort: 8080},
		},
		Mounts: []fakedocker.Mount{
			{Type: "volume", Name: "data", Source: "/var/lib/docker/volumes/data/_data", Destination: "/z", RW: true},
			{Type: "bind", Source: "/etc/x", Destination: "/a"},
		},
		Networks: []fakedocker.Endpoint{
			{NetworkID: "n2", NetworkName: "shop_front", IPv4: "10.0.1.2"},
			{NetworkID: "n1", NetworkName: "shop_back", IPv4: "10.0.0.2", IPv6: "fd00::2", MAC: "02:42:0a:00:00:02", Aliases: []string{"web"}},
		},
		MemLimit: 1 << 30, PidsLimit: 100, RestartPolicy: "always",
	}, "")
	got, err := c.Inspect(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	check(t, "image", got.ImageID, "sha256:123")
	check(t, "command", got.Command, "nginx -g daemon off;")
	check(t, "env", got.Env, []string{"A=1", "B=2"})
	check(t, "ports", got.Ports, []docker.Port{
		{ContainerPort: 80, Proto: "tcp", HostIP: "0.0.0.0", HostPort: 8080},
		{ContainerPort: 80, Proto: "tcp", HostIP: "::", HostPort: 8080},
		{ContainerPort: 80, Proto: "udp"},
		{ContainerPort: 443, Proto: "tcp"},
	})
	check(t, "mounts", got.Mounts, []docker.Mount{
		{Type: "bind", Source: "/etc/x", Destination: "/a"},
		{Type: "volume", Name: "data", Source: "/var/lib/docker/volumes/data/_data", Destination: "/z", RW: true},
	})
	check(t, "networks", got.Networks, []docker.Endpoint{
		{NetworkID: "n1", NetworkName: "shop_back", IPv4: "10.0.0.2", IPv6: "fd00::2", MAC: "02:42:0a:00:00:02", Aliases: []string{"web"}},
		{NetworkID: "n2", NetworkName: "shop_front", IPv4: "10.0.1.2"},
	})
	check(t, "limits", []any{got.MemLimit, got.PidsLimit, got.RestartPolicy}, []any{int64(1 << 30), int64(100), "always"})
}

func TestSparseDocuments(t *testing.T) {
	c := rawClient(t, map[string]string{
		"/containers/empty/json": `{"Id":"empty"}`,
		"/containers/nulls/json": `{"Id":"nulls","Path":"sh","Args":null,"Mounts":null,
			"Config":{"Env":null,"Labels":null,"ExposedPorts":{"53/udp":{},"bogus":{}}},
			"HostConfig":{"PidsLimit":null},
			"NetworkSettings":{"Ports":{"80/tcp":null},"Networks":{"x":null}}}`,
		"/containers/unlimited/json": `{"Id":"unlimited","HostConfig":{"PidsLimit":-1},"NetworkSettings":null}`,
		"/networks":                  `[{"Id":"n","Name":"none","Options":null,"Labels":null,"IPAM":{"Config":null}},{"IPAM":null}]`,
		"/volumes":                   `{"Volumes":[{"Name":"v","CreatedAt":"","Labels":null},{}]}`,
		"/images/json":               `[{"Id":"i","RepoTags":null},{"Id":"j","RepoTags":["<none>:<none>"]}]`,
		"/system/df":                 `{"Volumes":[{"Name":"a","UsageData":null},{"Name":"b","UsageData":{"Size":-1}},{"Name":"c","UsageData":{"Size":7}}]}`,
	})
	ctx := context.Background()
	if ct, err := c.Inspect(ctx, "empty"); err != nil || ct.Command != "" || len(ct.Ports) != 0 {
		t.Errorf("empty container: %+v, %v", ct, err)
	}
	ct, err := c.Inspect(ctx, "nulls")
	if err != nil {
		t.Fatal(err)
	}
	check(t, "command", ct.Command, "sh")
	check(t, "ports", ct.Ports, []docker.Port{{ContainerPort: 53, Proto: "udp"}, {ContainerPort: 80, Proto: "tcp"}})
	check(t, "networks", ct.Networks, []docker.Endpoint{{NetworkName: "x"}})
	if ct, err := c.Inspect(ctx, "unlimited"); err != nil || ct.PidsLimit != 0 {
		t.Errorf("unlimited container: %+v, %v", ct, err)
	}
	if l, err := c.ListNetworks(ctx); err != nil || len(l) != 2 || l[0].Project() != "" || l[0].Subnets != nil {
		t.Errorf("networks: %v, %v", l, err)
	}
	if l, err := c.ListVolumes(ctx); err != nil || len(l) != 2 || l[0].Project() != "" || !l[0].Created.IsZero() {
		t.Errorf("volumes: %v, %v", l, err)
	}
	if l, err := c.ListImages(ctx); err != nil || len(l) != 2 || !l[0].Dangling() || !l[1].Dangling() {
		t.Errorf("images: %v, %v", l, err)
	}
	// This answer has the shape used before API 1.52.
	sizes, err := c.VolumeSizes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check(t, "sizes", sizes, map[string]int64{"c": 7})
}

func TestListAndInspectRaw(t *testing.T) {
	d, c := startFake(t)
	ctx := context.Background()
	labels := map[string]string{docker.LabelProject: "shop"}
	d.Set(fakedocker.Container{ID: "abc", Name: "web"}, "")
	d.SetNetwork(fakedocker.Network{
		ID: "n1", Name: "shop_default", Driver: "bridge", Scope: "local", Internal: true, Labels: labels, Created: created,
		Subnets: []fakedocker.Subnet{{CIDR: "10.0.0.0/24", Gateway: "10.0.0.1"}},
		Options: map[string]string{"com.docker.network.bridge.name": "shop0"},
	}, "")
	d.SetVolume(fakedocker.Volume{
		Name: "shop_data", Driver: "local", Mountpoint: "/m", Scope: "local", Labels: labels, Created: created, Size: 5,
	}, "")
	d.SetVolume(fakedocker.Volume{Name: "unknown", Size: -1}, "")
	d.SetImage(fakedocker.Image{ID: "sha256:1", Tags: []string{"lib/nginx:1"}, Size: 9, Created: created}, "")

	networks, err := c.ListNetworks(ctx)
	if err != nil || len(networks) != 1 {
		t.Fatal(networks, err)
	}
	check(t, "network", *networks[0], docker.Network{
		ID: "n1", Name: "shop_default", Driver: "bridge", Scope: "local", Internal: true, Labels: labels, Created: created,
		Subnets: []docker.Subnet{{CIDR: "10.0.0.0/24", Gateway: "10.0.0.1"}},
		Options: map[string]string{"com.docker.network.bridge.name": "shop0"},
	})
	check(t, "network project", networks[0].Project(), "shop")

	volumes, err := c.ListVolumes(ctx)
	if err != nil || len(volumes) != 2 {
		t.Fatal(volumes, err)
	}
	check(t, "volume", *volumes[0], docker.Volume{
		Name: "shop_data", Driver: "local", Mountpoint: "/m", Scope: "local", Labels: labels, Created: created, Size: -1,
	})
	check(t, "volume project", volumes[0].Project(), "shop")
	sizes, err := c.VolumeSizes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check(t, "sizes", sizes, map[string]int64{"shop_data": 5})

	images, err := c.ListImages(ctx)
	if err != nil || len(images) != 1 {
		t.Fatal(images, err)
	}
	if i := images[0]; i.ID != "sha256:1" || i.Tags[0] != "lib/nginx:1" || i.Size != 9 || !i.Created.Equal(created) || i.Dangling() {
		t.Errorf("image: %+v", i)
	}

	for _, tc := range []struct {
		kind     docker.Kind
		id, want string
	}{
		{docker.KindContainer, "abc", `"Name": "/web"`},
		{docker.KindNetwork, "n1", `"Name": "shop_default"`},
		{docker.KindVolume, "shop_data", `"Name": "shop_data"`},
		{docker.KindImage, "sha256:1", `"Id": "sha256:1"`},
		{docker.KindImage, "lib/nginx:1", `"Id": "sha256:1"`},
	} {
		raw, err := c.InspectRaw(ctx, tc.kind, tc.id)
		if err != nil || !strings.HasPrefix(string(raw), "{\n  \"") || !strings.Contains(string(raw), "\n  "+tc.want) {
			t.Errorf("%s %s: %v\n%s", tc.kind, tc.id, err, raw)
		}
		if _, err := c.InspectRaw(ctx, tc.kind, "nope"); err == nil {
			t.Errorf("%s: expected an error for an unknown object", tc.kind)
		}
	}
	for _, kind := range []docker.Kind{docker.KindContainer, "bogus"} {
		if _, err := c.InspectRaw(ctx, kind, ""); err == nil {
			t.Errorf("%s: expected an error for an empty id", kind)
		}
	}
	if _, err := c.InspectRaw(ctx, "bogus", "x"); err == nil {
		t.Error("expected an error for an unknown kind")
	}
}

func TestSyncFailsOnAnyList(t *testing.T) {
	all := map[string]string{
		"/containers/json": `[]`, "/networks": `[]`, "/volumes": `{"Volumes":null}`, "/images/json": `[]`,
	}
	if err := docker.NewStore(rawClient(t, all)).Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	for missing := range all {
		answers := map[string]string{}
		for path, body := range all {
			if path != missing {
				answers[path] = body
			}
		}
		if err := docker.NewStore(rawClient(t, answers)).Sync(context.Background()); err == nil {
			t.Errorf("sync succeeded although %s failed", missing)
		}
	}
}

func TestStoreFollowsResourceEvents(t *testing.T) {
	d, c := startFake(t)
	d.SetNetwork(fakedocker.Network{ID: "n2", Name: "b"}, "")
	d.SetNetwork(fakedocker.Network{ID: "n1", Name: "c"}, "")
	d.SetVolume(fakedocker.Volume{Name: "v2"}, "")
	d.SetVolume(fakedocker.Volume{Name: "v1"}, "")
	d.SetImage(fakedocker.Image{ID: "i1"}, "")
	d.SetImage(fakedocker.Image{ID: "i0"}, "")
	d.SetImage(fakedocker.Image{ID: "i2", Tags: []string{"z:1"}}, "")
	d.SetImage(fakedocker.Image{ID: "i3", Tags: []string{"a:1"}}, "")
	s, _ := startStore(t, d, c, time.Millisecond)
	check(t, "networks", networkNames(s), "b c")
	check(t, "volumes", volumeSizes(s), "v1:-1 v2:-1")
	check(t, "images", imageNames(s), "a:1 z:1 i0 i1")

	want := "b c"
	for i, action := range []string{"create", "update"} {
		name := fmt.Sprintf("d%d", i)
		d.SetNetwork(fakedocker.Network{ID: name, Name: name}, action)
		want += " " + name
		waitFor(t, "network "+action, func() bool { return networkNames(s) == want })
	}
	d.RemoveNetwork("n2")
	waitFor(t, "network destroy", func() bool { return networkNames(s) == "c d0 d1" })

	d.SetVolume(fakedocker.Volume{Name: "v3"}, "create")
	waitFor(t, "volume create", func() bool { return volumeSizes(s) == "v1:-1 v2:-1 v3:-1" })
	d.RemoveVolume("v1")
	waitFor(t, "volume destroy", func() bool { return volumeSizes(s) == "v2:-1 v3:-1" })

	for i, action := range []string{"pull", "tag", "untag", "import", "load", "build", "prune"} {
		tag := fmt.Sprintf("b:%d", i)
		d.SetImage(fakedocker.Image{ID: "i2", Tags: []string{tag}}, action)
		waitFor(t, "image "+action, func() bool { return imageNames(s) == "a:1 "+tag+" i0 i1" })
	}
	d.RemoveImage("i0")
	waitFor(t, "image delete", func() bool { return strings.HasSuffix(imageNames(s), " i1") && len(s.Images()) == 3 })
}

func TestConnectRefreshesContainer(t *testing.T) {
	d, c := startFake(t)
	d.SetNetwork(fakedocker.Network{ID: "n1", Name: "front"}, "")
	s, _ := startStore(t, d, c, time.Millisecond)
	endpoints := func() []docker.Endpoint { return s.Containers()[0].Networks }

	d.Connect("n1", "sentinel", fakedocker.Endpoint{IPv4: "10.0.0.9"})
	waitFor(t, "connect", func() bool { return len(endpoints()) == 1 })
	check(t, "endpoint", endpoints()[0], docker.Endpoint{NetworkID: "n1", NetworkName: "front", IPv4: "10.0.0.9"})
	d.Disconnect("n1", "sentinel")
	waitFor(t, "disconnect", func() bool { return len(endpoints()) == 0 })
	for _, e := range s.Log() {
		if e.Kind != docker.KindNetwork || e.Name != "front" || e.Detail != "sentinel" {
			t.Errorf("unexpected log entry %+v", e)
		}
	}
}

func TestRelistCoalescing(t *testing.T) {
	d, c := startFake(t)
	s, _ := startStore(t, d, c, 50*time.Millisecond)
	before := d.Requests("/images/json")

	// Block the first re-list so that part of the burst arrives during it.
	release := d.Hold("/images/json")
	const n = 200
	for i := range n / 2 {
		d.SetImage(fakedocker.Image{ID: "i", Tags: []string{fmt.Sprintf("t:%d", i)}}, "tag")
	}
	waitFor(t, "first re-list", func() bool { return d.Requests("/images/json") > before })
	for i := range n / 2 {
		d.SetImage(fakedocker.Image{ID: "i", Tags: []string{fmt.Sprintf("t:%d", n/2+i)}}, "tag")
	}
	waitFor(t, "all events", func() bool { return len(s.Log()) == n })
	release()

	last := fmt.Sprintf("t:%d", n-1)
	waitFor(t, "final state", func() bool { return imageNames(s) == last })
	if got := d.Requests("/images/json") - before; got > n/10 {
		t.Errorf("%d events caused %d list requests", n, got)
	}
}

func TestVolumeSizes(t *testing.T) {
	d, c := startFake(t)
	d.SetVolume(fakedocker.Volume{Name: "a", Size: 10}, "")
	d.SetVolume(fakedocker.Volume{Name: "b", Size: 20}, "")
	s, ctx := startStore(t, d, c, time.Millisecond)
	if s.VolumeSizesAge() != math.MaxInt64 {
		t.Errorf("age before the first fetch: %v", s.VolumeSizesAge())
	}

	release := d.Hold("/system/df")
	for range 5 {
		s.RefreshVolumeSizes(ctx)
	}
	waitFor(t, "size request", func() bool { return d.Requests("/system/df") > 0 })
	s.RefreshVolumeSizes(ctx)
	check(t, "sizes while fetching", volumeSizes(s), "a:-1 b:-1")
	snapshot := s.Volumes()
	select {
	case <-s.Changed:
	default:
	}
	release()
	select {
	case <-s.Changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no change notification")
	}
	check(t, "sizes", volumeSizes(s), "a:10 b:20")
	check(t, "size in an older snapshot", snapshot[0].Size, int64(-1))
	check(t, "size requests", d.Requests("/system/df"), 1)
	if age := s.VolumeSizesAge(); age < 0 || age > time.Minute {
		t.Errorf("age after the fetch: %v", age)
	}

	d.SetVolume(fakedocker.Volume{Name: "c", Size: 30}, "create")
	waitFor(t, "sizes after a re-list", func() bool { return volumeSizes(s) == "a:10 b:20 c:-1" })
	d.RemoveVolume("a")
	waitFor(t, "removal", func() bool { return volumeSizes(s) == "b:20 c:-1" })
	d.SetVolume(fakedocker.Volume{Name: "a", Size: 1}, "create")
	waitFor(t, "recreated volume without its old size", func() bool { return volumeSizes(s) == "a:-1 b:20 c:-1" })

	s.RefreshVolumeSizes(ctx)
	waitFor(t, "second fetch", func() bool { return volumeSizes(s) == "a:1 b:20 c:30" })

	// A volume removed and recreated during a fetch gets no size from it.
	release = d.Hold("/system/df")
	asked := d.Requests("/system/df")
	s.RefreshVolumeSizes(ctx)
	waitFor(t, "third size request", func() bool { return d.Requests("/system/df") > asked })
	d.RemoveVolume("b")
	waitFor(t, "removal during the fetch", func() bool { return volumeSizes(s) == "a:1 c:30" })
	d.SetVolume(fakedocker.Volume{Name: "b", Size: 2}, "create")
	waitFor(t, "recreation during the fetch", func() bool { return volumeSizes(s) == "a:1 b:-1 c:30" })
	before := s.VolumeSizesAge()
	release()
	waitFor(t, "third fetch", func() bool { return s.VolumeSizesAge() < before })
	check(t, "sizes after the fetch", volumeSizes(s), "a:1 b:-1 c:30")
}

// Sizes that arrive before the volumes are known must not be lost.
func TestVolumeSizesBeforeSync(t *testing.T) {
	d, c := startFake(t)
	d.SetVolume(fakedocker.Volume{Name: "a", Size: 10}, "")
	s := docker.NewStore(c)
	s.RefreshVolumeSizes(context.Background())
	waitFor(t, "sizes", func() bool { return s.VolumeSizesAge() < math.MaxInt64 })
	if err := s.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	check(t, "sizes", volumeSizes(s), "a:10")
}

func TestPublished(t *testing.T) {
	c := &docker.Container{Ports: []docker.Port{
		{ContainerPort: 80, Proto: "tcp", HostIP: "0.0.0.0", HostPort: 8080},
		{ContainerPort: 80, Proto: "tcp", HostIP: "::", HostPort: 8080}, // same mapping
		{ContainerPort: 53, Proto: "udp", HostIP: "192.168.1.5", HostPort: 53},
		{ContainerPort: 5432, Proto: "tcp", HostIP: "127.0.0.1", HostPort: 5432},
		{ContainerPort: 9000, Proto: "tcp", HostIP: "::1", HostPort: 9000},
		{ContainerPort: 443, Proto: "tcp"}, // exposed only
	}}
	check(t, "published", c.Published(), 2)
	check(t, "none", (&docker.Container{}).Published(), 0)
}
