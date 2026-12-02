package kernel

import (
	"errors"
	"testing"
)

// A planner reprioritises a ready task: the next claim takes it first, and
// among equal priorities it keeps its original place. A worker cannot, and a
// task off the queue has no priority to change.
func TestReprioritizeReordersTheQueue(t *testing.T) {
	r := newRepo(t)
	p, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(p, w)
	for i, id := range []string{"a", "b", "c"} {
		mustAppend(t, r, p, Event{V: 1, Kind: KindFile, Task: id, Sections: map[string]string{"spec": id}}, 100)
		if err := r.MakeReady(keys, p, id, "", 0, int64(100+i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Reprioritize(p, "c", 5, keys, 200); err != nil {
		t.Fatal(err)
	}
	if err := r.Reprioritize(p, "a", 0, keys, 201); err != nil { // same priority: keeps its place ahead of b
		t.Fatal(err)
	}
	var order []string
	for range 3 {
		l, err := r.ClaimNext(w, nil, Pick{}, 300, 300, keys)
		if err != nil {
			t.Fatal(err)
		}
		order = append(order, l.Task)
	}
	if order[0] != "c" || order[1] != "a" || order[2] != "b" {
		t.Fatalf("claim order %v, want [c a b]", order)
	}
	if err := r.Reprioritize(p, "a", 9, keys, 400); !errors.Is(err, ErrNotReady) {
		t.Fatalf("reprioritised a claimed task: %v", err)
	}
	f := newFleet(t, map[string][]string{"w@justin": {RoleWorker}})
	if err := f.r.Reprioritize(f.agents["w@justin"], "a", 1, f.policy(t), 1); !errors.Is(err, ErrRole) {
		t.Fatalf("a worker reprioritised: %v", err)
	}
}

// Retargeting moves a task to another objective: the fold shows it there,
// later debits are charged to the new objective, a claim filtered by the
// new objective finds it at once, and the move itself spends nothing.
func TestRetargetMovesATaskAndItsLaterSpend(t *testing.T) {
	r := newRepo(t)
	p, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(p, w)
	for _, o := range []string{"old", "new"} {
		if _, err := r.WriteObjective(p, o, Objective{V: 1, Title: o, Budget: 10}, keys, 50); err != nil {
			t.Fatal(err)
		}
	}
	id := mustAppend(t, r, p, Event{V: 1, Kind: KindFile, Task: "t1", Objective: "old", Sections: map[string]string{"spec": "x"}}, 100)
	if err := r.MakeReady(keys, p, "t1", "old", 0, 100); err != nil {
		t.Fatal(err)
	}
	if err := r.Retarget(p, "t1", "new", keys, 110); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, r, w, Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Base: id, Text: "y"}, 120)
	st := stateOf(t, r, keys)
	if st.Tasks["t1"].Objective != "new" || st.Spend["old"].Spent != 1 || st.Spend["new"].Spent != 1 {
		t.Fatalf("objective %q spend %+v", st.Tasks["t1"].Objective, st.Spend)
	}
	if _, err := r.ClaimNext(w, nil, Pick{Objective: "old"}, 300, 130, keys); !errors.Is(err, ErrNotReady) {
		t.Fatalf("still claimable under the old objective: %v", err)
	}
	if l, err := r.ClaimNext(w, nil, Pick{Objective: "new"}, 300, 130, keys); err != nil || l.Task != "t1" {
		t.Fatalf("not claimable under the new objective: %v %v", l, err)
	}
}
