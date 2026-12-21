package ui

import (
	"time"

	"github.com/dpiegdon/dop/internal/docker"
	"github.com/dpiegdon/dop/internal/table"
)

// recentWindow is how long a container row stays marked after an event.
const recentWindow = 5 * time.Second

// quietActions are container events that say nothing about a container's
// state and would only bury the ones that do.
var quietActions = map[string]bool{
	"top": true, "resize": true, "attach": true, "detach": true, "export": true,
	"commit": true, "copy": true, "archive-path": true, "extract-to-dir": true,
}

var eventCols = []table.Col{
	{Title: "TIME", Width: 8},
	{Title: "KIND", Width: 9, Prio: 2},
	{Title: "EVENT", Width: 14},
	{Title: "NAME", Width: 16, Flex: true},
	{Title: "DETAIL", Width: 24, Prio: 1},
}

// observe is called for every new snapshot before screens refresh. It notes
// which containers had an event within recentWindow.
func (m *Model) observe() {
	m.recentIDs = nil
	for i := len(m.snap.Log) - 1; i >= 0; i-- {
		e := &m.snap.Log[i]
		if m.snap.Time.Sub(e.Time) > recentWindow {
			break
		}
		if e.Kind != docker.KindContainer || quietActions[e.Action] {
			continue
		}
		if m.recentIDs == nil {
			m.recentIDs = map[string]bool{}
		}
		m.recentIDs[e.ID] = true
	}
}

// recent reports whether something happened to the row's container lately.
func (m *Model) recent(r *table.Row) bool {
	return r.Kind == table.RowContainer && m.recentIDs[r.Container.ID]
}

func eventStyle(e *docker.LogEntry) table.Style {
	switch e.Action {
	case "die", "kill", "oom", "destroy", "delete":
		return table.Bad
	case "start", "create", "pull":
		return table.Good
	case "health_status":
		switch e.Detail {
		case "healthy":
			return table.Good
		case "unhealthy":
			return table.Bad
		}
		return table.Warn
	case "restart", "pause", "unpause", "disconnect":
		return table.Warn
	}
	return table.Plain
}

// eventPane returns the lines of the event pane, newest event first; none
// when it is hidden.
func (m *Model) eventPane() []string {
	n := m.eventLines()
	if n == 0 {
		return nil
	}
	cols := table.Fit(eventCols, m.width)
	lines := []string{styleHeader.Render(m.fit(table.HeaderLine(cols)))}
	for i := len(m.snap.Log) - 1; i >= 0 && len(lines) < n; i-- {
		e := &m.snap.Log[i]
		if e.Kind == docker.KindContainer && quietActions[e.Action] {
			continue
		}
		cells := []table.Cell{
			table.Text(e.Time.Local().Format("15:04:05")),
			table.Text(string(e.Kind)),
			table.Styled(e.Action, eventStyle(e)),
			table.Text(table.Clean(e.Name)),
			table.Text(table.Clean(e.Detail)),
		}
		lines = append(lines, table.Line(cols, cells, table.Plain, styled))
	}
	if len(lines) == 1 {
		lines = append(lines, styled(table.Dim, m.fit("no events since dop started")))
	}
	for len(lines) < n {
		lines = append(lines, "")
	}
	return lines
}
