// Package ring: see specs/ring.md.
package ring

// Ring keeps the last values pushed.
type Ring struct{}

// New makes a ring of n values.
func New(n int) *Ring { return &Ring{} }

// Push adds a value, dropping the oldest when the ring is full.
func (r *Ring) Push(v int) {}

// Items returns the values kept, oldest first.
func (r *Ring) Items() []int { return nil }

// Dropped counts the values pushed out.
func (r *Ring) Dropped() int { return 0 }
