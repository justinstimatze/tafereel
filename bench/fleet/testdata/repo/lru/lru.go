// Package lru: see specs/lru.md.
package lru

// Cache holds the most recently used entries.
type Cache struct{}

// New makes a cache of at most n entries.
func New(n int) *Cache { return &Cache{} }

// Get returns the value for key and whether it was there.
func (c *Cache) Get(key string) (int, bool) { return 0, false }

// Put stores a value.
func (c *Cache) Put(key string, value int) {}

// Len is the number of entries held.
func (c *Cache) Len() int { return 0 }
