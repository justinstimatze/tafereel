package kernel

import (
	"strings"
	"testing"
)

// A handoff carries its stall reason into the fold; a reason outside the
// list, or on any other kind, is refused as an invalid event, so no reader
// folds one.
func TestAReleaseCarriesItsReasonIntoTheFold(t *testing.T) {
	ok := Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "waiting on a key", Reason: "needs-access"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	st := Fold([]Recorded{
		{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, ID: "f", Agent: "a@x", At: 1},
		{Event: ok, ID: "h", Agent: "a@x", At: 2},
	})
	if h := st.Tasks["t1"].Handoffs; len(h) != 1 || h[0].Reason != "needs-access" {
		t.Fatalf("handoffs %+v", h)
	}
	bad := ok
	bad.Reason = "bored"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "needs-person") {
		t.Fatalf("an unknown reason: %v", err)
	}
	if err := (Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "x", Reason: "needs-access"}).Validate(); err == nil {
		t.Fatal("evidence carried a reason")
	}
}
