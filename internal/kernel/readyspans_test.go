package kernel

import (
	"reflect"
	"testing"
)

// A task's ready spans run from each ready marker to the next move in its
// chain (a claim), or to now while it is still ready; a release starts a
// new span, and a withdrawal ends one.
func TestReadySpansRunFromEachMarkerToTheNextMove(t *testing.T) {
	r := newRepo(t)
	a, p := newSigner("a1@justin"), newSigner("plan@justin")
	keys := keysOf(a, p)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(r.MakeReady(keys, p, "t1", "", 1, 100))
	_, err := r.Claim(a, "t1", 600, 150, keys)
	must(err)
	must(r.Release(a, "t1", "half done", 200, keys))
	must(r.MakeReady(keys, p, "t2", "", 1, 120))
	must(r.UnreadyAll(keys, p, []string{"t2"}, 130))
	spans, err := r.ReadySpans(keys, 300)
	must(err)
	if want := []Span{{200, 300}, {100, 150}}; !reflect.DeepEqual(spans["t1"], want) {
		t.Fatalf("t1 spans %v, want %v", spans["t1"], want)
	}
	if got := spans["t2"]; !reflect.DeepEqual(got, []Span{{120, 130}}) {
		t.Fatalf("t2 (withdrawn at 130) spans %v", got)
	}
}
