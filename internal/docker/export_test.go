package docker

import "time"

// SetRefreshRetryDelay changes the delay before a failed inspect is retried.
func SetRefreshRetryDelay(d time.Duration) { refreshRetryDelay = d }

// SetRelistDelay changes the coalescing delay; call it before Run.
func (s *Store) SetRelistDelay(d time.Duration) { s.relistDelay = d }
