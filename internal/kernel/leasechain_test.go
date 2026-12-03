package kernel

import (
	"errors"
	"strings"
	"testing"
)

// forge writes a lease marker the way an agent going around tafereel could:
// signed by s, chained to parent, with the task's head moved to it and each
// of set (ref -> "" to delete, else "marker") moved too. No check runs.
func forge(t *testing.T, r Repo, s Signer, parent string, l Lease, at int64, set map[string]string) string {
	t.Helper()
	m, err := r.marker(s, parent, l, at)
	if err != nil {
		t.Fatal(err)
	}
	for ref, to := range set {
		args := []string{"update-ref", ref, m}
		if to == "" {
			args = []string{"update-ref", "-d", ref}
		}
		if _, err := r.git("", args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.git("", "update-ref", HeadPrefix+l.Task, m); err != nil {
		t.Fatal(err)
	}
	return m
}

func droppedFor(st *State, task string) []string {
	var out []string
	for _, o := range st.Orphans {
		if o.Task == task && strings.HasPrefix(o.Reason, "lease marker dropped: ") {
			out = append(out, o.Reason)
		}
	}
	return out
}

// An agent with a key and no role reaps a live lease early by writing the
// marker itself. The reap is dropped and named, and the holder's work
// after it still counts.
func TestAForgedEarlyReapLeavesTheHoldersFencedWorkCounted(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w@justin": {RoleWorker}, "x@justin": nil})
	p, r, A := f.policy(t), f.r, f.agents
	mustAppend(t, r, A["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	if err := r.MakeReady(p, A["plan@justin"], "t1", "", 0, 101); err != nil {
		t.Fatal(err)
	}
	l, err := r.Claim(A["w@justin"], "t1", 600, 102, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.reopen(A["x@justin"], l, r.headOf("t1"), "reap", 200); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t1", Text: "after the forged reap", Fence: 1}, 300)
	st, _, err := NewReader(r, p).Read()
	if err != nil {
		t.Fatal(err)
	}
	if ev := st.Tasks["t1"].Evidence; len(ev) != 1 || len(st.Tasks["t1"].Fenced) != 0 {
		t.Fatalf("the holder's work after a forged reap: evidence %+v, fenced %+v", ev, st.Tasks["t1"].Fenced)
	}
	if d := droppedFor(st, "t1"); len(d) != 1 || !strings.Contains(d[0], "a reap by x@justin 502s before the lease expired") {
		t.Fatalf("dropped: %q", d)
	}
}

// A claim by an agent without the worker role, a claim that skips an
// epoch, and the end of a lease that was itself dropped are each left out
// of the lease history and named; the honest history around them stands.
func TestAForgedClaimAnEpochSkipAndAnEndOfADroppedLeaseAreEachDroppedAndNamed(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w@justin": {RoleWorker}, "x@justin": nil})
	p, r, A := f.policy(t), f.r, f.agents
	for _, task := range []string{"t2", "t3", "t4"} {
		mustAppend(t, r, A["plan@justin"], Event{Kind: KindFile, Task: task, Sections: map[string]string{"spec": "s"}}, 100)
		if err := r.MakeReady(p, A["plan@justin"], task, "", 0, 101); err != nil {
			t.Fatal(err)
		}
	}
	// t2: x, with no role, claims.
	rd := r.resolve(ReadyPrefix + "t2")
	forge(t, r, A["x@justin"], rd, Lease{Task: "t2", State: "claimed", Holder: "x@justin", Epoch: 1, Expires: 900}, 102,
		map[string]string{ReadyPrefix + "t2": "", ClaimPrefix + "t2": "marker"})
	// t3: w claims at epoch 3 over a ready marker at 0.
	rd = r.resolve(ReadyPrefix + "t3")
	forge(t, r, A["w@justin"], rd, Lease{Task: "t3", State: "claimed", Holder: "w@justin", Epoch: 3, Expires: 900}, 102,
		map[string]string{ReadyPrefix + "t3": "", ClaimPrefix + "t3": "marker"})
	mustAppend(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t3", Text: "under the skipped epoch", Fence: 3}, 110)
	// t4: w holds epoch 1; x renews it as its own, already expired, then
	// reaps that, which would end w's epoch 1.
	l, err := r.Claim(A["w@justin"], "t4", 600, 102, p)
	if err != nil {
		t.Fatal(err)
	}
	fake := forge(t, r, A["x@justin"], l.OID, Lease{Task: "t4", State: "claimed", Holder: "x@justin", Epoch: 1, Expires: 103}, 103,
		map[string]string{ClaimPrefix + "t4": "marker"})
	forge(t, r, A["x@justin"], fake, Lease{Task: "t4", State: "ready", EndedBy: "reap", Epoch: 1}, 104,
		map[string]string{ClaimPrefix + "t4": "", ReadyPrefix + "t4": "marker"})
	mustAppend(t, r, A["w@justin"], Event{Kind: KindEvidence, Task: "t4", Text: "after the forged end", Fence: 1}, 110)

	fences, err := r.Fences(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(fences["t2"]) != 0 || len(fences["t3"]) != 0 || fences["t4"][1].Holder != "w@justin" || fences["t4"][1].End != 0 {
		t.Fatalf("lease history kept a forged move: %+v", fences)
	}
	st, _, err := NewReader(r, p).Read()
	if err != nil {
		t.Fatal(err)
	}
	for task, want := range map[string][]string{
		"t2": {"x@justin claimed it without the worker role"},
		"t3": {"a claim at epoch 3 after a ready marker at 0"},
		"t4": {"a renewal by x@justin of a lease it does not hold", "ends a lease that was itself dropped"},
	} {
		got := strings.Join(droppedFor(st, task), "\n")
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: dropped %q, want %q named", task, got, w)
			}
		}
		if n := len(droppedFor(st, task)); n != len(want) {
			t.Errorf("%s: %d markers dropped, want %d: %q", task, n, len(want), got)
		}
	}
	if len(st.Tasks["t3"].Evidence) != 0 || len(st.Tasks["t4"].Evidence) != 1 {
		t.Fatalf("t3 evidence %+v (want fenced out), t4 evidence %+v (want kept)", st.Tasks["t3"].Evidence, st.Tasks["t4"].Evidence)
	}
}

// Where the policy requires independent verification, a holder that points
// the task's head back past its own claim, so the lease history no longer
// shows its tenure, still cannot verify the task: it wrote under a lease,
// and that work is kept in the record as fenced. Neither Verify nor a done
// marker it writes itself counts.
func TestAHolderThatErasesItsTenureStillCannotVerifyItsOwnWork(t *testing.T) {
	f := newFleet(t, map[string][]string{"h@justin": {RolePlanner, RoleWorker, RoleVerifier}})
	p := f.strict(t)
	r, h := f.r, f.agents["h@justin"]
	fid := mustAppend(t, r, h, Event{Kind: KindFile, Task: "t1",
		Sections: map[string]string{"spec": "s", "done-when": "- [ ] it works"}}, 100)
	if err := r.MakeReady(p, h, "t1", "", 0, 101); err != nil {
		t.Fatal(err)
	}
	queued := r.resolve(ReadyPrefix + "t1")
	l, err := r.Claim(h, "t1", 600, 102, p)
	if err != nil {
		t.Fatal(err)
	}
	mustAppend(t, r, h, Event{Kind: KindEvidence, Task: "t1", Text: "ran it", Ref: "run:1", Fence: l.Epoch}, 103)
	// The tick goes in unfenced, as the planner it also is.
	mustAppend(t, r, h, Event{Kind: KindPatch, Task: "t1", Section: "done-when", Base: fid,
		Text: "- [x] it works · run:1"}, 104)
	for _, c := range [][]string{
		{"update-ref", "-d", ClaimPrefix + "t1"},
		{"update-ref", ReadyPrefix + "t1", queued},
		{"update-ref", HeadPrefix + "t1", queued},
	} {
		if _, err := r.git("", c...); err != nil {
			t.Fatal(err)
		}
	}
	if fences, _ := r.Fences(p); len(fences["t1"]) != 0 {
		t.Fatalf("the tenure is still on record: %+v", fences["t1"])
	}
	read := func() *State {
		st, _, err := NewReader(r, p).Read()
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if err := r.Verify(h, "t1", read(), 105, p); !errors.Is(err, ErrNotVerifiable) || !strings.Contains(err.Error(), "wrote under a lease") {
		t.Fatalf("the holder verified its own work: %v", err)
	}
	st := read()
	forge(t, r, h, queued, Lease{Task: "t1", State: "done", Checked: st.Tasks["t1"].Sections["done-when"].Current.ID}, 106,
		map[string]string{ReadyPrefix + "t1": "", DonePrefix + "t1": "marker"})
	if st := read(); st.Tasks["t1"].Done != nil || !strings.Contains(st.Tasks["t1"].NotDone, "wrote under a lease") {
		t.Fatalf("a done marker the holder wrote itself counts: done %+v, not done %q", st.Tasks["t1"].Done, st.Tasks["t1"].NotDone)
	}
}

// An unsigned commit pushed onto a task's head is named and stepped over,
// so the honest history under it still fences.
func TestAnUnsignedCommitOnAHeadIsSteppedOverAndTheHistoryUnderItStands(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w@justin": {RoleWorker}})
	p, r, A := f.policy(t), f.r, f.agents
	mustAppend(t, r, A["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	if err := r.MakeReady(p, A["plan@justin"], "t1", "", 0, 101); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(A["w@justin"], "t1", 600, 102, p); err != nil {
		t.Fatal(err)
	}
	tree, err := r.git("", "mktree")
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.git("tree "+strings.TrimSpace(tree)+"\nparent "+r.headOf("t1")+"\nauthor x <x> 1 +0000\ncommitter x <x> 1 +0000\n\nready\n",
		"hash-object", "-t", "commit", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.git("", "update-ref", HeadPrefix+"t1", strings.TrimSpace(c)); err != nil {
		t.Fatal(err)
	}
	fences, err := r.Fences(p)
	if err != nil || fences["t1"][1].Holder != "w@justin" {
		t.Fatalf("the history under an unsigned head was cut: %+v %v", fences["t1"], err)
	}
	st, _, err := NewReader(r, p).Read()
	if err != nil {
		t.Fatal(err)
	}
	if d := droppedFor(st, "t1"); len(d) != 1 || !strings.Contains(d[0], "no key on record") {
		t.Fatalf("dropped: %q", d)
	}
}
