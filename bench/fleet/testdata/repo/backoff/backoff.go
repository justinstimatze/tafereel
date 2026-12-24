// Package backoff: see specs/backoff.md.
package backoff

import "time"

// Delay is how long to wait before retry number attempt, counted from 1.
func Delay(attempt int) time.Duration { return 0 }
