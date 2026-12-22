package main

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/collect"
	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
	"github.com/dpiegdon/dop/internal/sample"
)

func fakeClient(t *testing.T, d *fakedocker.Daemon) *docker.Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	go d.Serve(l)
	t.Cleanup(d.Close)
	c, err := docker.NewClient("unix://" + sock)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestFindContainer(t *testing.T) {
	d := fakedocker.New()
	for _, c := range []fakedocker.Container{
		{ID: "abc111", Name: "web"}, {ID: "abc222", Name: "db"}, {ID: "def333", Name: "abc"},
	} {
		c.State = "running"
		d.Set(c, "")
	}
	store := docker.NewStore(fakeClient(t, d))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := store.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ ref, id, err string }{
		{ref: "web", id: "abc111"},
		{ref: "abc222", id: "abc222"},
		{ref: "abc", id: "def333"}, // a name wins over ID prefixes
		{ref: "de", id: "def333"},
		{ref: "abc1", id: "abc111"},
		{ref: "ab", err: "matches 2 containers"},
		{ref: "nope", err: "no container named"},
	} {
		id, err := findContainer(store, tt.ref)
		if tt.err != "" {
			if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Errorf("%q: error %v, want %q", tt.ref, err, tt.err)
			}
			continue
		}
		if err != nil || id != tt.id {
			t.Errorf("%q: got %q, %v; want %q", tt.ref, id, err, tt.id)
		}
	}
}

func TestNewSource(t *testing.T) {
	local := fakeClient(t, fakedocker.New())
	remote, err := docker.NewClient("tcp://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	fallen := func(s collect.Source) bool {
		f, ok := s.(interface{ Fallen() bool })
		return ok && f.Fallen()
	}
	for _, tt := range []struct {
		name   string
		client *docker.Client
		fallen bool
	}{
		{"cgroup", local, false},
		{"api", local, true},
		{"auto", local, false},
		{"auto", remote, true},
	} {
		s, err := newSource(tt.name, tt.client, sample.Config{})
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		if fallen(s) != tt.fallen {
			t.Errorf("%s (local %v): fallback %v, want %v", tt.name, tt.client.Local(), fallen(s), tt.fallen)
		}
	}
	if _, err := newSource("bogus", local, sample.Config{}); err == nil {
		t.Error("an unknown source must be an error")
	}
}

func TestMouseDefault(t *testing.T) {
	for env, want := range map[string]bool{
		"": true, "on": true, "1": true, "off": false, "OFF": false, "0": false, "false": false, " no ": false,
	} {
		if mouseDefault(env) != want {
			t.Errorf("DOP_MOUSE=%q: %v, want %v", env, !want, want)
		}
	}
}

func TestParseArgs(t *testing.T) {
	o, err := parseArgs([]string{"-bjn", "3", "--sort=cpu", "-r", "-H", "tcp://h:1", "--delay", "2s", "-f", "web", "-oF"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !o.batch || !o.json || o.iterations != 3 || o.sortBy != "cpu" || !o.reverse || o.host != "tcp://h:1" ||
		o.interval != 2*time.Second || o.filter != "web" || !o.running || !o.flat || !o.mouse {
		t.Errorf("parsed %+v", o)
	}
	for _, line := range []string{"-v, --version", "-H, --host", "    --cgroup-root", "    --proc-root", "    --source"} {
		if !strings.Contains(usageText, line) {
			t.Errorf("usage lacks %q", line)
		}
	}
	for _, args := range [][]string{{"-v"}, {"--version"}} {
		if o, err := parseArgs(args, true); err != nil || !o.version {
			t.Errorf("%v: %+v, %v", args, o, err)
		}
	}
	if o, _ := parseArgs([]string{"--no-mouse"}, true); o.mouse {
		t.Error("--no-mouse must turn the mouse off")
	}
	if o, _ := parseArgs(nil, false); o.mouse {
		t.Error("the mouse must stay off when the environment turns it off")
	}
	for _, args := range [][]string{
		{"-version"}, {"-json"}, {"--j"}, {"-n", "1"}, {"-j"}, {"-b", "-n", "-1"}, {"-b", "-j", "-c", "x"},
		{"-d", "10ms"}, {"extra"}, {"--bogus"}, {"-x"},
	} {
		if _, err := parseArgs(args, true); err == nil {
			t.Errorf("%v must be an error", args)
		}
	}
}
