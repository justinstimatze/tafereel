package kernel

import (
	"bytes"
	"encoding/json"
	"fmt"
	mrand "math/rand"
	"sort"
	"testing"
)

// A Slim reader, read after every write of a random run of writes, holds
// what a fresh full read holds, with finished tasks slim, and reads any
// finished task whole; it gets there mostly by refolding only what moved,
// and keeps no event or text it read. The writes cover filings with short
// names, patches (stale ones too), evidence, comments and handoffs, leases
// with fenced writes, verdicts, closes, redactions, forged commits in a
// lane and clocks that step back.
func TestASlimReaderMatchesAFullReadAfterEveryWrite(t *testing.T) {
	const steps = 50
	for seed := int64(1); seed <= 2; seed++ {
		rng := mrand.New(mrand.NewSource(seed))
		r := newRepo(t)
		a, b, c := newSigner("ann"), newSigner("bob"), newSigner("cy")
		forger := Signer{Agent: "ann", Key: b.Key}
		signers := []Signer{a, b, c}
		keys := keysOf(a, b, c)
		slim := NewReader(r, keys)
		slim.Slim = true
		now := int64(1000)
		var tasks []string
		landed := map[int]int{} // op -> writes that changed the fold
		full := func() *State {
			st, _, err := NewReader(r, keys).Read()
			if err != nil {
				t.Fatal(err)
			}
			return st
		}
		for step := 0; step < steps; step++ {
			now += int64(rng.Intn(3))
			if rng.Intn(8) == 0 {
				now -= int64(rng.Intn(20))
			}
			s := signers[rng.Intn(len(signers))]
			task := ""
			if len(tasks) > 0 {
				task = tasks[rng.Intn(len(tasks))]
			}
			cur := full()
			op := rng.Intn(11)
			if task == "" {
				op = 0
			}
			if step == steps-1 && landed[9] == 0 { // a redaction at least once
				for _, id := range tasks {
					if tk := cur.Tasks[id]; tk != nil && len(tk.Evidence) > 0 && tk.Evidence[0].Text != RedactedText {
						op, task = 9, id
					}
				}
			}
			switch {
			case op < 2:
				task = fmt.Sprintf("t%d", len(tasks))
				tasks = append(tasks, task)
				e := Event{V: 1, Kind: KindFile, Task: task, Sections: map[string]string{"spec": "title " + task + "\nbody", "done-when": "- [x] ok · path:a@b"}}
				if rng.Intn(3) == 0 {
					e.Key = fmt.Sprintf("K-%d", 1+rng.Intn(12))
				}
				r.Append(s, 0, e, now)
			case op < 4:
				base := ""
				if tk := cur.Tasks[task]; tk != nil && rng.Intn(4) > 0 {
					base = tk.Sections["spec"].Current.ID
				}
				r.Append(s, 0, Event{V: 1, Kind: KindPatch, Task: task, Section: "spec", Text: fmt.Sprintf("title %s\nv%d", task, step), Base: base}, now)
			case op < 5:
				r.Append(s, 0, Event{V: 1, Kind: KindEvidence, Task: task, Text: fmt.Sprintf("ran %d", step), Ref: "commit:abcdef1"}, now)
			case op < 6:
				r.Append(s, 0, Event{V: 1, Kind: KindComment, Task: task, Text: fmt.Sprintf("said %d", step)}, now)
			case op < 7:
				if err := r.MakeReady(keys, s, task, "", 0, now); err == nil {
					if l, err := r.Claim(s, task, 600, now, keys); err == nil {
						r.Append(s, 0, Event{V: 1, Kind: KindEvidence, Task: task, Text: "under lease", Fence: l.Epoch}, now+1)
						r.Release(s, task, fmt.Sprintf("left at %d", step), now+2, keys)
					}
				}
			case op < 8:
				r.Verify(b, task, cur, now, keys)
			case op < 9:
				r.Close(s, task, "wontdo", "not needed", keys, now)
			case op < 10:
				if tk := cur.Tasks[task]; tk != nil && len(tk.Evidence) > 0 {
					if target, err := r.EventByID(tk.Evidence[0].ID, keys); err == nil {
						for _, by := range signers {
							if by.Agent == target.Agent {
								r.Redact(by, 0, target, now)
							}
						}
					}
				}
			default:
				r.Append(forger, 0, Event{V: 1, Kind: KindEvidence, Task: task, Text: "forged"}, now)
			}
			got, _, err := slim.Read()
			if err != nil {
				t.Fatal(err)
			}
			want := full()
			if want.Hash() != cur.Hash() {
				landed[op]++
			}
			if g, w := got.Slimmed().JSON(), want.Slimmed().JSON(); !bytes.Equal(g, w) {
				t.Fatalf("seed %d step %d: slim reader differs from a full read\n got %s\nwant %s", seed, step, g, w)
			}
			var finished []string
			for id, tk := range want.Tasks {
				if tk.IsFinished() {
					finished = append(finished, id)
				}
			}
			sort.Strings(finished)
			if len(finished) > 0 {
				id := finished[rng.Intn(len(finished))]
				tk := want.Tasks[id]
				whole, err := slim.Whole(id)
				if err != nil {
					t.Fatal(err)
				}
				g, _ := json.Marshal(whole)
				w, _ := json.Marshal(tk)
				if !bytes.Equal(g, w) {
					t.Fatalf("seed %d step %d: %s read whole differs\n got %s\nwant %s", seed, step, id, g, w)
				}
			}
			if len(slim.events) != 0 || len(slim.texts) != 0 {
				t.Fatalf("seed %d step %d: the slim reader keeps %d lanes of events and %d text stores", seed, step, len(slim.events), len(slim.texts))
			}
		}
		for name, ops := range map[string][]int{"file": {0, 1}, "patch": {2, 3}, "evidence": {4}, "comment": {5}, "lease": {6}, "redact": {9}} {
			n := 0
			for _, op := range ops {
				n += landed[op]
			}
			if n == 0 {
				t.Errorf("seed %d: no %s write changed the fold", seed, name)
			}
		}
		if slim.Refolds < steps/2 {
			t.Fatalf("seed %d: only %d of %d reads refolded per task", seed, slim.Refolds, steps)
		}
		t.Logf("seed %d: %d of %d reads refolded per task", seed, slim.Refolds, steps)
	}
}

// An agent's lane keeps its own order on a task even when another task's
// event sits between and its clock stepped back: refolded alone, the task
// lists the lane's two evidence entries in the order they were written, as
// a full read does.
func TestASlimRefoldKeepsALanesOrderAcrossAnotherTasksEvent(t *testing.T) {
	r := newRepo(t)
	a := newSigner("ann")
	keys := keysOf(a)
	slim := NewReader(r, keys)
	slim.Slim = true
	mustAppend(t, r, a, Event{Kind: KindFile, Task: "t0", Sections: map[string]string{"spec": "t0"}}, 100)
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t0", Text: "first"}, 110)
	mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "t1"}}, 111)
	if _, _, err := slim.Read(); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t0", Text: "second"}, 105) // the clock stepped back
	got, _, err := slim.Read()
	if err != nil {
		t.Fatal(err)
	}
	if slim.Refolds != 1 {
		t.Fatalf("refolds = %d, want 1", slim.Refolds)
	}
	ev := got.Tasks["t0"].Evidence
	if len(ev) != 2 || ev[0].Text != "first" || ev[1].Text != "second" {
		t.Fatalf("evidence = %+v, want first then second", ev)
	}
}

// A Slim reader started on a workspace a full read left a snapshot of
// holds its finished tasks slim from the first read, then refolds only
// what the next write touched, indexing what it loaded on the way.
func TestASlimReaderStartedFromASnapshotHoldsFinishedTasksSlim(t *testing.T) {
	r := newRepo(t)
	a, b := newSigner("ann"), newSigner("bob")
	keys := keysOf(a, b)
	mustAppend(t, r, a, Event{Kind: KindFile, Task: "t0", Sections: map[string]string{"spec": "t0\nbody", "done-when": "- [x] ok · path:a@b"}}, 100)
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t0", Text: "ran it"}, 101)
	mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "t1"}}, 102)
	st, _, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Verify(b, "t0", st, 103, keys); err != nil {
		t.Fatal(err)
	}
	full, _, err := NewReader(r, keys).Read() // folds and leaves a snapshot
	if err != nil {
		t.Fatal(err)
	}
	slim := NewReader(r, keys)
	slim.Slim = true
	got, _, err := slim.Read()
	if err != nil {
		t.Fatal(err)
	}
	if slim.CommitsRead != 0 {
		t.Fatalf("read %d commits; a snapshot was there to load", slim.CommitsRead)
	}
	if tk := got.Tasks["t0"]; tk == nil || !tk.Partial || len(tk.Evidence) != 0 {
		t.Fatalf("finished t0 = %+v, want it slim", tk)
	}
	if whole, err := slim.Whole("t0"); err != nil || len(whole.Evidence) != 1 || whole.Done == nil {
		t.Fatalf("t0 whole = %+v, %v", whole, err)
	}
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t1", Text: "more"}, 104)
	got, _, err = slim.Read()
	if err != nil {
		t.Fatal(err)
	}
	if slim.Refolds != 1 || len(got.Tasks["t1"].Evidence) != 1 {
		t.Fatalf("refolds %d, t1 = %+v", slim.Refolds, got.Tasks["t1"])
	}
	if g, w := got.Slimmed().JSON(), full.Slimmed().JSON(); bytes.Equal(g, w) {
		t.Fatal("the write did not reach the slim state")
	}
}

// A finished task that lost its short name to another task reads whole all
// the same, with the name a full fold gives it: none.
func TestAFinishedTaskThatLostItsShortNameReadsWhole(t *testing.T) {
	r := newRepo(t)
	a, b := newSigner("ann"), newSigner("bob")
	keys := keysOf(a, b)
	mustAppend(t, r, a, Event{Kind: KindFile, Task: "x", Key: "K-1", Sections: map[string]string{"spec": "x"}}, 100)
	mustAppend(t, r, b, Event{Kind: KindFile, Task: "u", Key: "K-1", Sections: map[string]string{"spec": "u\nbody"}}, 101)
	mustAppend(t, r, b, Event{Kind: KindEvidence, Task: "u", Text: "ran it"}, 102)
	if err := r.Close(b, "u", "wontdo", "a duplicate", keys, 103); err != nil {
		t.Fatal(err)
	}
	slim := NewReader(r, keys)
	slim.Slim = true
	if _, _, err := slim.Read(); err != nil {
		t.Fatal(err)
	}
	full, _, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	whole, err := slim.Whole("u")
	if err != nil {
		t.Fatal(err)
	}
	g, _ := json.Marshal(whole)
	w, _ := json.Marshal(full.Tasks["u"])
	if !bytes.Equal(g, w) {
		t.Fatalf("u read whole differs\n got %s\nwant %s", g, w)
	}
}

// A Slim reader started after writes that came since the last snapshot
// loads that snapshot and refolds only what moved since, from the tips it
// records, rather than folding everything again.
func TestASlimReaderRefoldsFromAnOlderSnapshot(t *testing.T) {
	r := newRepo(t)
	a := newSigner("ann")
	keys := keysOf(a)
	mustAppend(t, r, a, Event{Kind: KindFile, Task: "t0", Sections: map[string]string{"spec": "t0"}}, 100)
	mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "t1"}}, 101)
	if _, _, err := NewReader(r, keys).Read(); err != nil { // leaves a snapshot
		t.Fatal(err)
	}
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t1", Text: "since"}, 102)
	slim := NewReader(r, keys)
	slim.Slim = true
	got, _, err := slim.Read()
	if err != nil {
		t.Fatal(err)
	}
	if slim.Refolds != 1 {
		t.Fatalf("refolds = %d: the older snapshot was not refolded from", slim.Refolds)
	}
	want, _, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	if g, w := got.Slimmed().JSON(), want.Slimmed().JSON(); !bytes.Equal(g, w) {
		t.Fatalf("differs from a full read\n got %s\nwant %s", g, w)
	}
	if got.Tip != want.Tip {
		t.Fatalf("tip %s, want %s", got.Tip, want.Tip)
	}
}
