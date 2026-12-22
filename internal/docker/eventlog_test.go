package docker_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/fakedocker"
)

func TestLogEntries(t *testing.T) {
	d, c := startFake(t)
	s, _ := startStore(t, d, c, time.Millisecond)
	start := time.Now()
	id := strings.Repeat("0123456789abcdef", 4)
	web := fakedocker.Container{ID: id, Name: "web", State: "exited", ExitCode: 137}
	named := map[string]string{"name": "web"}

	d.Set(web, "oom")
	d.EmitEvent("container", "kill", id, map[string]string{"name": "web", "signal": "9"})
	d.Emit(id, "die")
	d.Emit(id, "exec_create: sh")
	d.Emit(id, "exec_die")
	d.Emit(id, "top")
	d.EmitEvent("container", "health_status: healthy", id, named)
	d.EmitEvent("container", "start", id, nil)
	d.EmitEvent("network", "connect", "n1", map[string]string{"name": "front", "container": id})
	d.EmitEvent("network", "disconnect", "n1", map[string]string{"name": "front", "container": "fedcba9876543210"})
	d.EmitEvent("network", "connect", "n1", nil)
	d.EmitEvent("volume", "mount", "data", nil)
	d.EmitEvent("volume", "unmount", "data", nil)
	d.EmitEvent("volume", "create", "a_long_volume_name", nil)
	d.EmitEvent("image", "pull", "library/nginx:latest", nil)
	d.EmitEvent("image", "delete", "sha256:"+id, map[string]string{"name": "sha256:" + id})
	d.EmitEvent("plugin", "enable", "x", nil)

	want := []string{
		"container|oom|web|",
		"container|kill|web|signal 9",
		"container|die|web|exit 137",
		"container|health_status|web|healthy",
		"container|start|0123456789ab|",
		"network|connect|front|web",
		"network|disconnect|front|fedcba987654",
		"network|connect|n1|",
		"volume|create|a_long_volume_name|",
		"image|pull|library/nginx:latest|",
		"image|delete|0123456789ab|",
		"container|destroy|web|",
	}
	// Remove the container only once the connect event, whose entry needs its
	// name, was handled.
	waitFor(t, "log entries", func() bool { return len(s.Log()) >= len(want)-1 })
	d.Remove(id)
	waitFor(t, "destroy entry", func() bool { return len(s.Log()) >= len(want) })
	var got []string
	for _, e := range s.Log() {
		got = append(got, fmt.Sprintf("%s|%s|%s|%s", e.Kind, e.Action, e.Name, e.Detail))
		if e.Time.Before(start) || e.Time.After(time.Now()) {
			t.Errorf("%s: time %v", e.Action, e.Time)
		}
	}
	check(t, "log", got, want)
	check(t, "id", s.Log()[0].ID, id)
}

func TestLogTimeFallback(t *testing.T) {
	c := rawClient(t, map[string]string{
		"/containers/json": `[]`, "/networks": `[]`, "/volumes": `{}`, "/images/json": `[]`,
		"/events": `{"Type":"container","Action":"prune","time":1700000000}`,
	})
	s := docker.NewStore(c)
	go s.Run(t.Context())
	waitFor(t, "event", func() bool { return len(s.Log()) > 0 })
	if got := s.Log()[0].Time; !got.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("time %v", got)
	}
}

func TestLogCap(t *testing.T) {
	d, c := startFake(t)
	s, _ := startStore(t, d, c, time.Millisecond)
	const n = 620
	for i := range n {
		d.EmitEvent("volume", "create", fmt.Sprint(i), nil)
	}
	waitFor(t, "last entry", func() bool {
		l := s.Log()
		return len(l) > 0 && l[len(l)-1].Name == fmt.Sprint(n-1)
	})
	l := s.Log()
	if len(l) != 500 || l[0].Name != fmt.Sprint(n-500) {
		t.Errorf("%d entries, the oldest is %s", len(l), l[0].Name)
	}
}
