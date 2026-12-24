package intervals

import (
	"reflect"
	"testing"
)

func TestIntervals(t *testing.T) {
	in := [][2]int{{8, 9}, {1, 2}, {5, 2}, {12, 10}, {3, 4}, {9, 9}}
	kept := append([][2]int(nil), in...)
	if got, want := Merge(in), [][2]int{{1, 5}, {8, 9}, {10, 12}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Merge = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(in, kept) {
		t.Errorf("the input was changed to %v", in)
	}
	if got, want := Merge([][2]int{{3, 4}, {1, 2}}), [][2]int{{1, 2}, {3, 4}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Merge = %v, want %v", got, want)
	}
	if got := Merge(nil); len(got) != 0 {
		t.Errorf("Merge(nil) = %v", got)
	}
}
