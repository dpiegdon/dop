package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

func TestEventPane(t *testing.T) {
	snap := snapshot(60, 30)
	at := func(ago time.Duration) time.Time { return snap.Time.Add(-ago) }
	snap.Log = []docker.LogEntry{
		{Time: at(time.Hour), Kind: docker.KindImage, Action: "pull", Name: "nginx:1.27"},
		{Time: at(time.Minute), Kind: docker.KindContainer, Action: "die", ID: "solo", Name: "solo", Detail: "exit 137"},
		{Time: at(2 * time.Second), Kind: docker.KindContainer, Action: "top", ID: "shop-b", Name: "shop-b"},
		{Time: at(time.Second), Kind: docker.KindContainer, Action: "health_status", ID: "shop-a", Name: "shop-a", Detail: "unhealthy"},
	}
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 140, Height: 18}, snap)

	if view := m.View(); strings.Contains(view, "EVENT") {
		t.Fatalf("event pane must be hidden by default:\n%s", view)
	}
	m = send(m, key("e"))
	view := m.View()
	lines := strings.Split(view, "\n")
	if len(lines) != 18 {
		t.Fatalf("view has %d lines, want 18", len(lines))
	}
	// Newest first, quiet events left out.
	health := strings.Index(view, "health_status")
	die := strings.Index(view, "exit 137")
	pull := strings.Index(view, "nginx:1.27")
	if health < 0 || die < health || pull < die || strings.Contains(view, " top ") {
		t.Errorf("event order or content wrong:\n%s", view)
	}

	// Only the container with a fresh, meaningful event is marked.
	for _, line := range lines {
		marked := strings.Contains(line, "●")
		switch {
		case strings.Contains(line, "├ a"), strings.Contains(line, "└ a"):
			if !marked {
				t.Errorf("shop-a should be marked: %q", line)
			}
		case marked:
			t.Errorf("unexpected mark: %q", line)
		}
	}

	m = send(m, key("e"))
	if strings.Contains(m.View(), "exit 137") {
		t.Error("e should hide the pane again")
	}
}

func TestEventPaneEmptyAndSmall(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 100, Height: 7}, snapshot(60, 30), key("e"))
	view := m.View()
	if n := strings.Count(view, "\n") + 1; n != 7 || strings.Contains(view, "EVENT") {
		t.Errorf("a 7-line screen has no room for the pane; got %d lines:\n%s", n, view)
	}
	m = send(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	if !strings.Contains(m.View(), "no events since dop started") {
		t.Errorf("empty pane should say so:\n%s", m.View())
	}
}
