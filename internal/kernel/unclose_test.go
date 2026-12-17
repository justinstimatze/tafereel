package kernel

import (
	"errors"
	"testing"
)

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

// A close written once a task is open again folds after the unclose that
// opened it, though the closer's clock is behind the unclose's: the close
// stands, rather than being dropped as the task being already closed and
// the unclose then reopening it.
func TestACloseWrittenAfterAnUncloseStandsWhateverTheClocks(t *testing.T) {
	f := newFleet(t, map[string][]string{"pa@casey": {RolePlanner}, "pb@casey": {RolePlanner}})
	pol := f.policy(t)
	pa, pb := f.agents["pa@casey"], f.agents["pb@casey"]
	mustAppend(t, f.r, pa, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "x"}}, 100)
	if err := f.r.Close(pa, "t1", "wontdo", "not needed", pol, 110); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Unclose(pa, "t1", "needed after all", pol, 120); err != nil {
		t.Fatal(err)
	}
	// pb reads the task open and closes it, its clock a second behind.
	if err := f.r.Close(pb, "t1", "duplicate", "same as t2", pol, 119); err != nil {
		t.Fatal(err)
	}
	if c := stateOf(t, f.r, pol).Tasks["t1"]; c.Closed == nil || c.ClosedAs != "duplicate" || c.Closed.By != pb.Agent {
		t.Fatalf("the close written after the unclose was lost: closed=%+v as=%q", c.Closed, c.ClosedAs)
	}
}

// The worker that filed a task may take back only its own close: a
// planner's close on that task is refused when written, and an unclose
// that reached a lane anyway is dropped by the fold.
func TestAFilerTakesBackOnlyItsOwnClose(t *testing.T) {
	f := newFleet(t, map[string][]string{"pm@casey": {RolePlanner}, "w1@casey": {RoleWorker}})
	pol := f.policy(t)
	pm, w := f.agents["pm@casey"], f.agents["w1@casey"]
	mustAppend(t, f.r, w, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "x"}}, 100)
	mustAppend(t, f.r, w, Event{V: 1, Kind: KindFile, Task: "t2", Sections: map[string]string{"spec": "y"}}, 100)
	if err := f.r.Close(pm, "t1", "wontdo", "out of scope", pol, 110); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Close(w, "t2", "wontdo", "filed by mistake", pol, 110); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Unclose(w, "t1", "I still want it", pol, 120); !errors.Is(err, ErrRole) {
		t.Fatalf("the filer took back a planner's close: %v", err)
	}
	if _, err := f.r.Unclose(w, "t2", "wanted after all", pol, 120); err != nil {
		t.Fatalf("the filer could not take back its own close: %v", err)
	}
	closed := stateOf(t, f.r, pol).Tasks["t1"].Closed
	mustAppend(t, f.r, w, Event{V: 1, Kind: KindUnclose, Task: "t1", Text: "I still want it", Base: closed.ID}, 130)
	st := stateOf(t, f.r, pol)
	if c := st.Tasks["t1"]; c.Closed == nil || c.Closed.By != pm.Agent || len(c.Uncloses) != 0 {
		t.Fatalf("the fold let the filer take back a planner's close: closed=%+v uncloses=%v", c.Closed, c.Uncloses)
	}
	if st.Tasks["t2"].Closed != nil {
		t.Fatalf("t2 still closed after its filer took its own close back")
	}
}
