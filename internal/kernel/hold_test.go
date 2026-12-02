package kernel

import (
	"errors"
	"strings"
	"testing"
)

// A hold counts only from a person's own agent: a planner's or worker's is
// dropped by the fold. The newest of a task's holds and lifts stands, so a
// lift ends the hold and a later hold starts another.
func TestOnlyAPersonsOwnAgentHoldsATaskAndTheNewestHoldOrLiftStands(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w1@justin": {RoleWorker}})
	doc := f.policy(t).Doc
	doc.Agents = copyAgents(doc.Agents)
	desk := newSigner("desk@justin")
	doc.Agents["desk@justin"] = Delegation{Key: pubOf(desk), Personal: true}
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	p := f.policy(t)
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindHold, Task: "t1", Text: "a planner stops it"}, 101)
	mustAppend(t, f.r, f.agents["w1@justin"], Event{Kind: KindHold, Task: "t1", Text: "a worker stops it"}, 102)
	if h := Hold(stateOf(t, f.r, p).Tasks["t1"]); h != nil {
		t.Fatalf("a task agent's hold stands: %+v", h)
	}
	mustAppend(t, f.r, desk, Event{Kind: KindHold, Task: "t1", Text: "wrong customer, stop"}, 103)
	st := stateOf(t, f.r, p)
	err := Held(st.Tasks["t1"])
	if !errors.Is(err, ErrHeld) || !strings.Contains(err.Error(), "desk@justin held t1") || !strings.Contains(err.Error(), "wrong customer, stop") {
		t.Fatalf("held: %v", err)
	}
	if MayTake(st.Tasks["t1"], "w1@justin") == nil {
		t.Fatal("a held task may be taken")
	}
	mustAppend(t, f.r, desk, Event{Kind: KindUnhold, Task: "t1"}, 104)
	if h := Hold(stateOf(t, f.r, p).Tasks["t1"]); h != nil {
		t.Fatalf("a lifted hold stands: %+v", h)
	}
	mustAppend(t, f.r, desk, Event{Kind: KindHold, Task: "t1", Text: "again"}, 105)
	if h := Hold(stateOf(t, f.r, p).Tasks["t1"]); h == nil || h.Text != "again" {
		t.Fatalf("a second hold: %+v", h)
	}
}

// A hold names its reason and a lift carries none, so the two can never be
// mistaken for each other in the fold.
func TestAHoldNeedsAReasonAndALiftCarriesNone(t *testing.T) {
	for _, e := range []Event{
		{V: 1, Kind: KindHold, Task: "t1"},
		{V: 1, Kind: KindUnhold, Task: "t1", Text: "why"},
	} {
		if e.Validate() == nil {
			t.Errorf("%s with text %q: accepted", e.Kind, e.Text)
		}
	}
}
