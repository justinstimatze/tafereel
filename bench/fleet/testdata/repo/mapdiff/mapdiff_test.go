package mapdiff

import (
	"reflect"
	"testing"
)

func TestMapdiff(t *testing.T) {
	old := map[string]string{"a": "1", "b": "2", "c": "", "z": "9", "y": "8"}
	new := map[string]string{"a": "1", "b": "3", "d": "", "e": "5", "c": "x"}
	want := Changes{Added: []string{"d", "e"}, Removed: []string{"y", "z"}, Changed: []string{"b", "c"}}
	if got := Diff(old, new); !reflect.DeepEqual(got, want) {
		t.Errorf("Diff = %+v, want %+v", got, want)
	}
	if got := Diff(old, old); !reflect.DeepEqual(got, Changes{}) {
		t.Errorf("Diff of a map with itself = %+v", got)
	}
	if got := Diff(nil, map[string]string{"k": ""}); !reflect.DeepEqual(got, Changes{Added: []string{"k"}}) {
		t.Errorf("Diff from nil = %+v", got)
	}
}
