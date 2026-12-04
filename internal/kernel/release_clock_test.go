package kernel

import "testing"

// A release whose holder's last write under the lease is dated after the
// now the release began with (a lane never goes back, so a status undo
// written a second later carries the handoff with it) still keeps that
// write and the handoff: the release is dated no earlier than them.
func TestAReleaseIsNeverDatedBeforeTheHoldersLastWrite(t *testing.T) {
	r := newRepo(t)
	p, a := newSigner("planner"), newSigner("alice")
	keys := keysOf(p, a)
	mustAppend(t, r, p, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 90)
	r.MakeReady(keysOf(p), p, "t1", "", 0, 100)
	l, err := r.Claim(a, "t1", 60, 100, keys)
	if err != nil {
		t.Fatal(err)
	}
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t1", Text: "ran it", Fence: l.Epoch}, 121)
	if err := r.Release(a, "t1", "stopped here", 120, keys); err != nil {
		t.Fatal(err)
	}
	st, _, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	task := st.Tasks["t1"]
	if len(task.Handoffs) != 1 || len(task.Evidence) != 1 {
		t.Fatalf("handoffs %+v evidence %+v orphans %+v", task.Handoffs, task.Evidence, st.Orphans)
	}
}
