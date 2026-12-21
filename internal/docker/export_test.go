package docker

import "time"

// SetRelistDelay changes the coalescing delay; call it before Run.
func (s *Store) SetRelistDelay(d time.Duration) { s.relistDelay = d }
