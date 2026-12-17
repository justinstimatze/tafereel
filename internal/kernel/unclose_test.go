package kernel

import "testing"

// An unclose takes back only the close it names, and only while that close
// stands: one naming a close already taken back is dropped, so it cannot
// undo a later close, whatever its clock says. One naming the standing
// close is folded after it even when dated before it.
func TestAnUncloseTakesBackOnlyTheStandingCloseItNames(t *testing.T) {
	f := newFleet(t, map[string][]string{"pm@casey": {RolePlanner}})
	pol := f.policy(t)
	pm := f.agents["pm@casey"]
	mustAppend(t, f.r, pm, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "x"}}, 100)
	if err := f.r.Close(pm, "t1", "wontdo", "not needed", pol, 110); err != nil {
		t.Fatal(err)
	}
	first := stateOf(t, f.r, pol).Tasks["t1"].Closed.ID
	// Dated before the close it names: still folded after it.
	mustAppend(t, f.r, pm, Event{V: 1, Kind: KindUnclose, Task: "t1", Text: "needed", Base: first}, 105)
	if st := stateOf(t, f.r, pol); st.Tasks["t1"].Closed != nil || st.Tasks["t1"].Status != "Backlog" {
		t.Fatalf("after the unclose: closed=%+v status=%q", st.Tasks["t1"].Closed, st.Tasks["t1"].Status)
	}
	if err := f.r.Close(pm, "t1", "obsolete", "superseded", pol, 130); err != nil {
		t.Fatal(err)
	}
	// A second unclose naming the first close, which no longer stands.
	mustAppend(t, f.r, pm, Event{V: 1, Kind: KindUnclose, Task: "t1", Text: "stale", Base: first}, 140)
	if c := stateOf(t, f.r, pol).Tasks["t1"]; c.Closed == nil || c.ClosedAs != "obsolete" || len(c.Uncloses) != 1 {
		t.Fatalf("a stale unclose undid a later close: closed=%+v uncloses=%d", c.Closed, len(c.Uncloses))
	}
}
