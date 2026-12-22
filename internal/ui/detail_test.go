package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/sample"
	"github.com/dpiegdon/dop/internal/table"
)

func openDetail(deps Deps, kind docker.Kind, id string) Model {
	m := openResources(deps, 140)
	m.push(newDetail(kind, id))
	return m
}

// moveTo puts the cursor on the link to the given object.
func moveTo(t *testing.T, m Model, kind docker.Kind, id string) Model {
	t.Helper()
	d := m.top().(*detail)
	m = send(m, key("g"))
	if d.list.index() < 0 {
		m = send(m, key("down")) // shows the cursor on the first line
	}
	for range d.rows {
		if r := d.rows[d.list.cursor]; r.kind == kind && r.id == id {
			return m
		}
		m = send(m, key("down"))
	}
	t.Fatalf("no link to %s %s in:\n%s", kind, id, m.View())
	return m
}

func TestContainerDetail(t *testing.T) {
	m := openDetail(Deps{}, docker.KindContainer, webID)
	wantView(t, m,
		"dop  container: shop-web-1", "aaaaaaaaaaaa", "shop/web  (newer image available locally)", "serve --all",
		"running, healthy", "3, policy always", "1h ago", "cpu 1.5 cores, memory 512M, pids none",
		"0.0.0.0:8080 → 80/tcp", "9000/tcp (not published)",
		"/etc/web → /conf  ro", "→ volume", "shop_data → /data  rw",
		"→ shop_front", "10.0.0.2  02:42:0a:00:00:02  aliases web, www",
		"com.docker.compose.service=web", "MODE=••••••", "TOKEN=••••••", "e env")
	rejectView(t, m, "hunter2", "prod")

	m = send(m, key("e"))
	wantView(t, m, "TOKEN=hunter2", "MODE=prod")
	if m.showEvents {
		t.Error("e should not reach the global handler from a container")
	}
	m = send(m, key("e"))
	rejectView(t, m, "hunter2")

	wantView(t, openDetail(Deps{}, docker.KindContainer, dbID), "exited, exit code 137", "never", "cpu none, memory none")
}

func TestOtherDetails(t *testing.T) {
	m := openDetail(Deps{}, docker.KindNetwork, frontID)
	wantView(t, m, "dop  network: shop_front", "f0f0f0f0f0f0", "10.0.0.0/24, gateway 10.0.0.1", "rx 2.0K/s, tx 100/s on br-f0f0f0f0f0f0",
		"→ shop-web-1", "aliases web, www  0.0.0.0:8080 → 80/tcp", "com.docker.compose.project=shop")
	view := m.View()
	if strings.Index(view, "shop-db-1") > strings.Index(view, "shop-web-1") {
		t.Error("containers should be sorted by name")
	}
	if m = send(m, key("e")); !m.showEvents {
		t.Error("e should toggle the events outside of container details")
	}

	wantView(t, openDetail(Deps{}, docker.KindVolume, "shop_data"),
		"dop  volume: shop_data", "/var/lib/shop_data", "not computed yet", "→ shop-db-1", "/pg  ro", "→ shop-web-1", "/data  rw")
	wantView(t, openDetail(Deps{}, docker.KindVolume, "scratch"), "1.0M", "Used by", "none")

	wantView(t, openDetail(Deps{}, docker.KindImage, newWeb),
		"dop  image: shop/web:latest", "4e34e34e34e3", "20M", "Containers of an older image of this tag", "→ shop-web-1", "was 01d01d01d01d")
	m = openDetail(Deps{}, docker.KindImage, oldWeb)
	wantView(t, m, "none (dangling)", "→ shop-web-1")
	rejectView(t, m, "older image")
}

func TestFollowingLinks(t *testing.T) {
	m := openDetail(Deps{}, docker.KindContainer, webID)
	m = send(moveTo(t, m, docker.KindNetwork, frontID), key("enter"))
	wantView(t, m, "dop  network: shop_front")
	m = send(moveTo(t, m, docker.KindContainer, dbID), key("right"))
	wantView(t, m, "dop  container: shop-db-1")
	m = send(moveTo(t, m, docker.KindImage, pgImage), key("enter"))
	wantView(t, m, "dop  image: postgres:16")

	for _, want := range []string{"dop  container: shop-db-1", "dop  network: shop_front", "dop  container: shop-web-1", "[1 containers]"} {
		m = send(m, key("esc"))
		wantView(t, m, want)
	}
}

func TestDetailCursorFollowsLink(t *testing.T) {
	m := moveTo(t, openDetail(Deps{}, docker.KindContainer, webID), docker.KindNetwork, frontID)
	snap := resourceSnapshot()
	snap.Entries[0].C.Ports = nil // moves everything below up
	m = send(m, snap)
	d := m.top().(*detail)
	if got := d.rows[d.list.cursor]; got.id != frontID {
		t.Errorf("cursor moved off the network link to %+v", got)
	}
}

func TestDetailGone(t *testing.T) {
	for _, tt := range []struct {
		kind docker.Kind
		id   string
	}{
		{docker.KindContainer, webID}, {docker.KindNetwork, frontID}, {docker.KindVolume, "shop_data"}, {docker.KindImage, pgImage},
	} {
		m := openDetail(Deps{}, tt.kind, tt.id)
		title := strings.SplitN(m.View(), "\n", 2)[0]
		m = send(m, SnapshotMsg{Time: resourceSnapshot().Time}, key("down"), key("enter"))
		wantView(t, m, string(tt.kind)+" is gone")
		if got := strings.SplitN(m.View(), "\n", 2)[0]; got != title {
			t.Errorf("title changed from %q to %q", title, got)
		}
		if n := len(m.top().(*detail).rows); n != 1 {
			t.Errorf("%s: %d lines, want 1", tt.kind, n)
		}
	}
}

func TestDetailTextIsClean(t *testing.T) {
	c := &docker.Container{ID: "x", Name: "a\x1bb", Command: "sh -c \"a\nb\"", Labels: map[string]string{"k": "v\x1b[2J"}, Env: []string{"E=1\r2"}}
	snap := table.Snapshot{Entries: []table.Entry{{C: c}}}
	_, lines := detailLines(&snap, table.Totals{}, docker.KindContainer, "x", true)
	for _, l := range lines {
		for _, span := range l.cell {
			if strings.ContainsAny(span.Text, "\x1b\n\r") {
				t.Errorf("control characters in %q", span.Text)
			}
		}
	}
}

// pressRaw presses I and returns the command fetching the document.
func pressRaw(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(key("I"))
	if cmd == nil {
		t.Fatal("I should return a command")
	}
	return next.(Model), cmd
}

func TestRawJSON(t *testing.T) {
	var asked []string
	var fail error
	deps := Deps{InspectRaw: func(kind docker.Kind, id string) ([]byte, error) {
		asked = append(asked, string(kind)+" "+id)
		return []byte("{\n  \"Id\": \"" + id + "\",\n  \"Env\": \"TOKEN=hunter2\"\n}\n"), fail
	}}

	m, cmd := pressRaw(t, openDetail(deps, docker.KindContainer, webID))
	wantView(t, m, "dop  container: shop-web-1  (raw)", "loading…")
	if len(asked) != 0 {
		t.Error("the daemon must not be asked from within Update")
	}
	m = send(m, cmd())
	wantView(t, m, `"Id": "aaaaaaaaaaaa1111"`, "TOKEN=hunter2")
	rejectView(t, m, "loading")
	if len(asked) != 1 || asked[0] != "container "+webID {
		t.Errorf("asked for %q", asked)
	}
	m = send(m, key("esc"))
	wantView(t, m, "TOKEN=••••••")

	// An answer for a view that was left must not show up in the next one.
	m, stale := pressRaw(t, m)
	m = send(m, key("esc"), key("esc"))
	m.push(newDetail(docker.KindVolume, "shop_data"))
	m, cmd = pressRaw(t, m)
	m = send(m, stale())
	wantView(t, m, "dop  volume: shop_data  (raw)", "loading…")
	rejectView(t, m, webID)
	m = send(m, cmd())
	wantView(t, m, `"Id": "shop_data"`)

	fail = errors.New("no such\x1b volume")
	m, cmd = pressRaw(t, send(m, key("esc")))
	m = send(m, cmd())
	wantView(t, m, "error: no such? volume")
}

func TestRawJSONWithoutDeps(t *testing.T) {
	m := openDetail(Deps{}, docker.KindImage, pgImage)
	next, cmd := m.Update(key("I"))
	if cmd != nil || len(next.(Model).stack) != 1 {
		t.Error("I without InspectRaw should do nothing")
	}
}

func TestRawJSONScrolls(t *testing.T) {
	deps := Deps{InspectRaw: func(docker.Kind, string) ([]byte, error) {
		return []byte("first" + strings.Repeat("\nx", 100) + "\nlast"), nil
	}}
	m, cmd := pressRaw(t, openDetail(deps, docker.KindImage, pgImage))
	m = send(m, cmd())
	rejectView(t, m, "last")
	m = send(m, key("G"))
	wantView(t, m, "last")
	rejectView(t, m, "first")
}

func TestDetailMemoryAndPressure(t *testing.T) {
	known := func(n uint64) sample.Value { return sample.Value{N: n, OK: true} }
	metrics := sample.Metrics{
		OK: true,
		Memory: sample.Memory{
			Current: known(1000 << 20), Peak: known(1 << 30), Anon: known(810 << 20), File: known(100 << 20),
			ActiveFile: known(60 << 20), InactiveFile: known(40 << 20), Swap: known(12 << 20), SwapLimit: known(512 << 20),
			Events: sample.MemoryEvents{Low: known(0), High: known(0), Max: known(41), OOM: known(2), OOMKill: known(1)},
		},
		PSI: sample.PSI{
			CPU: sample.Pressure{Some: sample.Stall{OK: true, Avg10: 45.25, Avg60: 12.3, Avg300: 2}, Full: sample.Stall{OK: true}},
			IO:  sample.Pressure{Some: sample.Stall{OK: true, Avg10: 100}},
		},
	}
	// lines returns the details of the web container with metrics m.
	lines := func(m sample.Metrics, state string) []detailLine {
		snap := table.Snapshot(resourceSnapshot())
		snap.Entries[0].M = m
		snap.Entries[0].C.State = state
		_, lines := detailLines(&snap, table.Totals{}, docker.KindContainer, webID, false)
		return lines
	}
	text := func(lines []detailLine) string {
		var b strings.Builder
		for _, l := range lines {
			for _, span := range l.cell {
				b.WriteString(span.Text)
			}
			b.WriteByte('\n')
		}
		return b.String()
	}

	all := lines(metrics, "running")
	want := `
Memory
  current      1000M
  peak         1.0G
  anon         810M  81%
  file         100M  10%  active 60M, inactive 40M
  swap         12M, limit 512M
  events       low 0, high 0, max 41, oom 2, oom_kill 1
Pressure
  % of time some or all tasks were stalled, over 10 s, 60 s, 300 s
  cpu          some  45.2%  12.3%   2.0%   full   0.0%   0.0%   0.0%
  io           some 100.0%   0.0%   0.0%
Mounts
`
	want = strings.Replace(want, "1000M", table.Bytes(1000<<20), 1)
	if got := text(all); !strings.Contains(got, want) {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	styles := map[string]table.Style{}
	for _, l := range all {
		for _, span := range l.cell {
			styles[strings.TrimSpace(span.Text)] = span.Style
		}
	}
	for s, want := range map[string]table.Style{
		"high 0": table.Plain, "max 41": table.Warn, "oom 2": table.Bad, "oom_kill 1": table.Bad,
		"45.2%": table.Bad, "12.3%": table.Warn, "2.0%": table.Plain,
	} {
		if got, ok := styles[s]; !ok || got != want {
			t.Errorf("%q has style %d (found: %v), want %d", s, got, ok, want)
		}
	}

	metrics.Memory.SwapLimit = known(sample.NoLimit)
	if got := text(lines(metrics, "running")); !strings.Contains(got, "12M, no limit") {
		t.Errorf("unlimited swap:\n%s", got)
	}
	failed := metrics
	failed.OK = false
	for name, got := range map[string]string{
		"not running":    text(lines(metrics, "exited")),
		"no metrics":     text(lines(failed, "running")),
		"unknown values": text(lines(sample.Metrics{OK: true}, "running")),
	} {
		if strings.Contains(got, "Memory\n") || strings.Contains(got, "Pressure\n") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}
