package lru

type Cache struct {
	n    int
	keys []string // oldest use first
	vals map[string]int
}

func New(n int) *Cache { return &Cache{n: n, vals: map[string]int{}} }

func (c *Cache) use(key string) {
	for i, k := range c.keys {
		if k == key {
			c.keys = append(c.keys[:i], c.keys[i+1:]...)
			break
		}
	}
	c.keys = append(c.keys, key)
}

func (c *Cache) Get(key string) (int, bool) {
	v, ok := c.vals[key]
	if ok {
		c.use(key)
	}
	return v, ok
}

func (c *Cache) Put(key string, value int) {
	c.use(key)
	c.vals[key] = value
	if len(c.keys) > c.n {
		delete(c.vals, c.keys[0])
		c.keys = c.keys[1:]
	}
}

func (c *Cache) Len() int { return len(c.keys) }
