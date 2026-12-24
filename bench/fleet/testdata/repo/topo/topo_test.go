package topo

import (
	"reflect"
	"testing"
)

func TestTopo(t *testing.T) {
	needs := map[string][]string{"ship": {"test", "docs"}, "test": {"build"}, "docs": nil, "build": {"fetch", "fetch"}, "alarm": {"ship"}}
	want := []string{"docs", "fetch", "build", "test", "ship", "alarm"}
	if got, err := Order(needs); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Order = %v, %v, want %v", got, err, want)
	}
	if got, err := Order(nil); err != nil || len(got) != 0 {
		t.Errorf("Order(nil) = %v, %v", got, err)
	}
	for _, bad := range []map[string][]string{{"a": {"a"}}, {"a": {"b"}, "b": {"c"}, "c": {"a"}, "d": nil}} {
		if got, err := Order(bad); err == nil {
			t.Errorf("Order(%v) = %v, want an error", bad, got)
		}
	}
}
