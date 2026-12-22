package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

func typeText(m Model, text string) Model {
	for _, r := range text {
		m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return m
}

func TestDetailSearch(t *testing.T) {
	m := openDetail(Deps{}, docker.KindContainer, webID)
	d := m.top().(*detail)
	texts := d.texts()
	var hits []int
	for i, text := range texts {
		if strings.Contains(strings.ToLower(text), "shop") {
			hits = append(hits, i)
		}
	}
	if len(hits) < 2 {
		t.Fatalf("the fixture should mention shop on several lines: %d", len(hits))
	}

	m = send(m, key("/"))
	if !m.top().capturing() {
		t.Fatal("/ should open the search prompt")
	}
	m = typeText(m, "SHOP")
	wantView(t, m, "search: SHOP█")
	m = send(m, key("enter"))
	d = m.top().(*detail)
	if d.list.index() != hits[0] || len(m.stack) != 1 {
		t.Fatalf("enter: cursor %d, want %d; stack %d", d.list.index(), hits[0], len(m.stack))
	}
	wantView(t, m, "search: SHOP (", "matches)")
	if view := m.View(); !strings.Contains(view, styled(styleMatch, "shop")) {
		t.Errorf("matches should be highlighted, also in the selected line:\n%q", view)
	}
	wantWidth(t, "search", m, 140)

	m = send(m, key("n"))
	if got := m.top().(*detail).list.index(); got != hits[1] {
		t.Errorf("n: cursor %d, want %d", got, hits[1])
	}
	m = send(m, key("N"), key("N"))
	if got := m.top().(*detail).list.index(); got != hits[0] {
		t.Errorf("N past the first match stays: cursor %d, want %d", got, hits[0])
	}
	wantView(t, m, "no match above")

	m = send(m, key("esc"))
	if d := m.top().(*detail); d.find.search.text != "" || len(m.stack) != 1 {
		t.Error("esc should clear the search first")
	}
	if m = send(m, key("esc")); len(m.stack) != 0 {
		t.Error("a second esc should go back")
	}

	// q and other keys are text while typing.
	m = openDetail(Deps{}, docker.KindContainer, webID)
	m = typeText(send(m, key("/")), "qi?")
	if d := m.top().(*detail); d.find.search.text != "qi?" || len(m.stack) != 1 {
		t.Errorf("typed %q, stack %d", d.find.search.text, len(m.stack))
	}
	m = send(m, key("enter"))
	wantView(t, m, "no match")
}

func TestRawSearchAndToggle(t *testing.T) {
	deps := Deps{InspectRaw: func(docker.Kind, string) ([]byte, error) {
		return []byte("{\n  \"Id\": \"abc\",\n  \"Name\": \"Web\",\n  \"Image\": \"web:1\"\n}\n"), nil
	}}
	m := openDetail(deps, docker.KindContainer, webID)
	next, cmd := m.Update(key("i"))
	if cmd == nil {
		t.Fatal("i in the details should fetch the raw document")
	}
	m = send(next.(Model), cmd())
	if _, ok := m.top().(*raw); !ok {
		t.Fatalf("i should open the raw view, got %T", m.top())
	}
	m = send(typeText(send(m, key("/")), "web"), key("enter"))
	if r := m.top().(*raw); r.list.index() != 2 || r.find.hits != 2 {
		t.Errorf("search: cursor %d, %d matching lines; want 2, 2", r.list.index(), r.find.hits)
	}
	wantView(t, m, "(raw)  search: web (2 matches)")
	m = send(m, key("n"))
	if got := m.top().(*raw).list.index(); got != 3 {
		t.Errorf("n: cursor %d, want 3", got)
	}
	m = send(m, key("n"))
	wantView(t, m, "no match below")

	m = send(m, key("i"))
	if _, ok := m.top().(*detail); !ok || len(m.stack) != 1 {
		t.Errorf("i in the raw view should return to the details, got %T", m.top())
	}
}

func TestMark(t *testing.T) {
	cell := table.Cell{{Text: "ab", Style: table.Bold}, {Text: "cdef"}, {Text: "gh", Style: table.Warn}}
	var got []string
	for _, s := range mark(cell, [][2]int{{1, 3}, {5, 7}}) {
		if s.Text != "" {
			mark := ""
			if s.Style == styleMatch {
				mark = "*"
			}
			got = append(got, mark+s.Text)
		}
	}
	if want := "a *b *c de *f *g h"; strings.Join(got, " ") != want {
		t.Errorf("mark: %q, want %q", strings.Join(got, " "), want)
	}
}

func TestPromptEditing(t *testing.T) {
	m := send(New(table.Options{}, Deps{}), tea.WindowSizeMsg{Width: 120, Height: 12}, snapshot(60, 30))
	m = typeText(send(m, key("/")), "web")
	m = send(m, tea.KeyMsg{Type: tea.KeyCtrlU})
	if c := cs(m); c.filter.text != "" || !c.filter.typing {
		t.Fatalf("ctrl+u clears the text and keeps the prompt: %q, typing %v", c.filter.text, c.filter.typing)
	}
	m = send(typeText(m, "db"), key("enter"))
	if c := cs(m); c.filter.text != "db" || c.filter.typing {
		t.Fatalf("enter keeps the text: %q", c.filter.text)
	}
	// esc while typing restores what was there before.
	m = send(typeText(send(m, key("/")), "xyz"), key("esc"))
	if c := cs(m); c.filter.text != "db" || c.filter.typing || len(m.stack) != 0 {
		t.Errorf("esc cancels the change: %q, typing %v", c.filter.text, c.filter.typing)
	}
	// Outside the prompt esc clears the filter.
	if m = send(m, key("esc")); cs(m).filter.text != "" {
		t.Error("esc outside the prompt clears the filter")
	}
}
