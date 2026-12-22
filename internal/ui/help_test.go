package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

func TestHelpScreen(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 100, Height: 12}, snapshot(60, 30), key("?"))
	v := send(New(table.Options{}, Deps{Version: "1.2.3"}), tea.WindowSizeMsg{Width: 100, Height: 12}, key("?")).View()
	if first, _, _ := strings.Cut(stripANSI(v), "\n"); !strings.HasPrefix(first, "dop  keys ") || !strings.HasSuffix(first, " 1.2.3") || len(first) != 100 {
		t.Errorf("the title should end with the version at the right edge: %q", first)
	}
	view := m.View()
	for _, want := range []string{"dop  keys", "Everywhere", "containers, networks, volumes, images", "next, previous view"} {
		if !strings.Contains(view, want) {
			t.Errorf("help lacks %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Logs") {
		t.Errorf("the end of the help should need scrolling on 12 lines:\n%s", view)
	}
	m = send(m, key("?")) // already open: no second copy
	if len(m.stack) != 1 {
		t.Fatalf("stack depth %d, want 1", len(m.stack))
	}
	m = send(m, key("end"))
	if view := m.View(); !strings.Contains(view, "jump to the newest line") {
		t.Errorf("end should scroll to the last line:\n%s", view)
	}
	m = send(m, key("esc"))
	if len(m.stack) != 0 || !strings.Contains(m.View(), "[1 containers]") {
		t.Error("esc should return to the container table")
	}

	// Not while typing a filter, and reachable from other screens.
	m = send(m, key("/"), key("?"))
	if len(m.stack) != 0 || cs(m).filter.text != "?" {
		t.Errorf("? while filtering is text: stack %d, filter %q", len(m.stack), cs(m).filter.text)
	}
	m = send(m, key("esc"), key("2"), key("?"))
	if _, ok := m.top().(*help); !ok {
		t.Error("? should open help from the networks view")
	}
}

func TestHelpFitsNarrowTerminal(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 50, Height: 60}, snapshot(60, 30), key("?"))
	wantWidth(t, "help", m, 50)
}

func TestHintsStartWithTheirKey(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 120, Height: 12}, snapshot(60, 30))
	screens := []screen{m.top(), newProcs("solo"), newLogs("solo"), newDetail(docker.KindContainer, "solo"), &help{}, newNetworks(), newVolumes(), newImages()}
	for _, s := range screens {
		for _, item := range strings.Split(s.help(&m), "  ") {
			key, desc, ok := strings.Cut(item, " ")
			if !ok || key == "" || strings.ContainsAny(desc, "<>") {
				t.Errorf("%T: hint %q is not a key followed by a description", s, item)
			}
		}
		if n := len([]rune(s.help(&m))); n > 100 {
			t.Errorf("%T: hints are %d cells wide, want at most 100", s, n)
		}
	}
}
