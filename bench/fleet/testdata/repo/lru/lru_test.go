package lru

import "testing"

func TestLru(t *testing.T) {
	c := New(2)
	c.Put("a", 1)
	c.Put("b", 2)
	c.Get("a")
	c.Put("c", 3)
	if _, ok := c.Get("b"); ok {
		t.Error("b was used longest ago and is still held")
	}
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Errorf("a = %d, %v", v, ok)
	}
	c.Put("c", 4)
	if v, ok := c.Get("c"); !ok || v != 4 || c.Len() != 2 {
		t.Errorf("c = %d, %v with %d held", v, ok, c.Len())
	}
	c.Put("a", 5)
	c.Put("d", 6)
	if _, ok := c.Get("c"); ok {
		t.Error("putting a did not count as a use")
	}
	none := New(0)
	none.Put("a", 1)
	if _, ok := none.Get("a"); ok || none.Len() != 0 {
		t.Error("New(0) held an entry")
	}
}
