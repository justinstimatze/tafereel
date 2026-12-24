// Package tokens: see specs/tokens.md.
package tokens

import "time"

// Bucket is a token bucket.
type Bucket struct{}

// New makes a full bucket.
func New(size int, every time.Duration) *Bucket { return &Bucket{} }

// Allow takes a token, if there is one.
func (b *Bucket) Allow(now time.Time) bool { return false }
