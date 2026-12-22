package docker_test

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
)

func startFake(t *testing.T) (*fakedocker.Daemon, *docker.Client) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := fakedocker.New()
	go d.Serve(l)
	t.Cleanup(d.Close)
	c, err := docker.NewClient("unix://" + sock)
	if err != nil {
		t.Fatal(err)
	}
	return d, c
}

// waitFor polls cond until it holds or the test times out.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// names returns "name:state" for every container.
func names(s *docker.Store) []string {
	var out []string
	for _, c := range s.Containers() {
		out = append(out, c.Name+":"+c.State)
	}
	return out
}

func TestInspectFields(t *testing.T) {
	d, c := startFake(t)
	started := time.Now().Add(-time.Hour).Truncate(time.Second)
	d.Set(fakedocker.Container{
		ID: "abc", Name: "shop-web-1", Image: "nginx:1", State: "running", Health: "healthy",
		Pid: 42, StartedAt: started, RestartCount: 3, NetworkMode: "shop_default", CPULimit: 1.5,
		Labels: map[string]string{docker.LabelProject: "shop", docker.LabelService: "web"},
	}, "")
	got, err := c.Inspect(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "shop-web-1" || got.Image != "nginx:1" || got.State != "running" ||
		got.Health != "healthy" || got.Pid != 42 || got.RestartCount != 3 ||
		got.NetworkMode != "shop_default" || got.CPULimit != 1.5 || !got.StartedAt.Equal(started) ||
		got.Project() != "shop" || got.Service() != "web" || !got.Running() {
		t.Fatalf("unexpected container: %+v", got)
	}
	if _, err := c.Inspect(context.Background(), "nope"); err == nil {
		t.Fatal("expected an error for an unknown container")
	}
}

func TestStoreFollowsEvents(t *testing.T) {
	d, c := startFake(t)
	d.Set(fakedocker.Container{ID: "a", Name: "alpha", State: "running"}, "")
	d.Set(fakedocker.Container{ID: "b", Name: "beta", State: "exited"}, "")

	s := docker.NewStore(c)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	waitFor(t, "initial sync", func() bool {
		return slices.Equal(names(s), []string{"alpha:running", "beta:exited"})
	})

	d.Set(fakedocker.Container{ID: "c", Name: "gamma", State: "running"}, "start")
	waitFor(t, "new container", func() bool { return len(s.Containers()) == 3 })

	d.Set(fakedocker.Container{ID: "a", Name: "alpha", State: "exited", ExitCode: 1}, "die")
	waitFor(t, "state change", func() bool {
		return slices.Equal(names(s), []string{"alpha:exited", "beta:exited", "gamma:running"})
	})

	// exec events must not trigger an inspect: change the state silently
	// and check that an exec event does not pick it up.
	d.Set(fakedocker.Container{ID: "b", Name: "beta", State: "running"}, "exec_start: sh")
	d.Emit("b", "top")
	d.Remove("c")
	waitFor(t, "removal", func() bool { return len(s.Containers()) == 2 })
	if !slices.Equal(names(s), []string{"alpha:exited", "beta:exited"}) {
		t.Fatalf("exec event caused a refresh: %v", names(s))
	}
}

func TestStoreReconnects(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	listen := func() *fakedocker.Daemon {
		l, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		d := fakedocker.New()
		go d.Serve(l)
		return d
	}
	d1 := listen()
	d1.Set(fakedocker.Container{ID: "a", Name: "alpha", State: "running"}, "")

	c, err := docker.NewClient("unix://" + sock)
	if err != nil {
		t.Fatal(err)
	}
	s := docker.NewStore(c)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, "initial sync", func() bool { return len(s.Containers()) == 1 })

	d1.Emit("a", "pause")
	waitFor(t, "log entry", func() bool { return len(s.Log()) == 1 })

	d1.Close()
	waitFor(t, "connection error", func() bool { return s.Err() != nil })

	d2 := listen()
	defer d2.Close()
	d2.Set(fakedocker.Container{ID: "b", Name: "beta", State: "running"}, "")
	d2.SetVolume(fakedocker.Volume{Name: "data"}, "")
	waitFor(t, "resync after reconnect", func() bool {
		return s.Err() == nil && slices.Equal(names(s), []string{"beta:running"})
	})
	if len(s.Volumes()) != 1 {
		t.Errorf("volumes were not resynced: %v", s.Volumes())
	}
	if len(s.Log()) != 1 {
		t.Errorf("log was not kept across the reconnect: %v", s.Log())
	}
}

func TestNewClientHosts(t *testing.T) {
	for _, host := range []string{"ssh://host", "10.0.0.1:2375", "unix://"} {
		if _, err := docker.NewClient(host); err == nil {
			t.Errorf("expected %q to be rejected", host)
		}
	}
	c, err := docker.NewClient("tcp://10.0.0.1:2375")
	if err != nil || c.Local() {
		t.Errorf("tcp host: err %v, local %v", err, c != nil && c.Local())
	}
}

func TestStoreRetriesFailedInspect(t *testing.T) {
	docker.SetRefreshRetryDelay(10 * time.Millisecond)
	d, c := startFake(t)
	s, _ := startStore(t, d, c, time.Millisecond)

	d.FailInspect(2)
	d.Set(fakedocker.Container{ID: "late", Name: "late", State: "running"}, "start")
	waitFor(t, "the container after failed inspects", func() bool { return slices.Contains(names(s), "late:running") })
}

// A container whose inspect hangs is left out; the others still appear.
func TestSyncSkipsStuckContainer(t *testing.T) {
	d, c := startFake(t)
	c.SetTimeout(100 * time.Millisecond)
	d.Set(fakedocker.Container{ID: "ok", Name: "ok", State: "running"}, "")
	d.Set(fakedocker.Container{ID: "stuck", Name: "stuck", State: "running"}, "")
	release := d.Hold("/containers/stuck/json")
	s := docker.NewStore(c)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Sync(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if got := names(s); !slices.Equal(got, []string{"ok:running"}) {
		t.Errorf("after sync: %v", got)
	}
	release()
	waitFor(t, "retry of the stuck container", func() bool { return len(s.Containers()) == 2 })
}
