package ring

import (
	"reflect"
	"testing"
)

func TestRing(t *testing.T) {
	r := New(3)
	r.Push(1)
	r.Push(2)
	if got := r.Items(); !reflect.DeepEqual(got, []int{1, 2}) || r.Dropped() != 0 {
		t.Errorf("Items = %v, dropped %d", got, r.Dropped())
	}
	for v := 3; v <= 8; v++ {
		r.Push(v)
	}
	got := r.Items()
	if !reflect.DeepEqual(got, []int{6, 7, 8}) || r.Dropped() != 5 {
		t.Errorf("Items = %v, dropped %d", got, r.Dropped())
	}
	got[0] = 99
	if again := r.Items(); again[0] != 6 {
		t.Errorf("changing the slice changed the ring: %v", again)
	}
	defer func() {
		if recover() == nil {
			t.Error("New(0) did not panic")
		}
	}()
	New(0)
}
