package docker

import (
	"slices"
	"strings"
	"time"
)

// maxLog is the number of log entries kept.
const maxLog = 500

// LogEntry is one event of interest to a human.
type LogEntry struct {
	Time   time.Time
	Kind   Kind
	Action string
	ID     string
	Name   string
	Detail string // exit code, signal, health, ... depending on Action
}

// Log returns the most recent events, oldest first.
func (s *Store) Log() []LogEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.log)
}

func (s *Store) logEvent(ev Event) {
	kind := Kind(ev.Type)
	switch kind {
	case KindContainer:
		if strings.HasPrefix(ev.Action, "exec_") || quietActions[ev.Action] {
			return
		}
	case KindVolume:
		if ev.Action == "mount" || ev.Action == "unmount" {
			return
		}
	case KindNetwork, KindImage:
	default:
		return
	}

	attrs := ev.Actor.Attributes
	e := LogEntry{
		Time:   ev.when(),
		Kind:   kind,
		Action: ev.Action,
		ID:     ev.Actor.ID,
		Name:   attrs["name"],
	}
	if e.Name == "" {
		e.Name = ev.Actor.ID
		// A volume's ID is its name.
		if kind == KindContainer || kind == KindNetwork {
			e.Name = shortID(e.Name)
		}
	}
	// Image events name an untagged image by its full ID.
	if strings.HasPrefix(e.Name, "sha256:") {
		e.Name = shortID(e.Name)
	}

	s.mu.Lock()
	switch action, rest, _ := strings.Cut(ev.Action, ": "); action {
	case "die":
		e.Detail = labelled("exit ", attrs["exitCode"])
	case "kill":
		e.Detail = labelled("signal ", attrs["signal"])
	case "health_status":
		e.Action, e.Detail = action, rest
	case "connect", "disconnect":
		if kind == KindNetwork {
			id := attrs["container"]
			if c := s.containers[id]; c != nil {
				e.Detail = c.Name
			} else {
				e.Detail = shortID(id)
			}
		}
	}
	if len(s.log) >= maxLog {
		s.log = slices.Delete(s.log, 0, len(s.log)-maxLog+1)
	}
	s.log = append(s.log, e)
	s.mu.Unlock()
	s.notify()
}

// labelled returns label+value, or "" if there is no value.
func labelled(label, value string) string {
	if value == "" {
		return ""
	}
	return label + value
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	return id[:min(len(id), 12)]
}
