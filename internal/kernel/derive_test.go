package kernel

import (
	"errors"
	"sync"
	"testing"
)

func stateOf(t *testing.T, r Repo, a Auth) *State {
	t.Helper()
	st, _, err := NewReader(r, a).Read()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Two fleets on separate clones see the same red check. They derive the same
// task id, the task is filed and readied once in effect, and of the two
// fleets' workers exactly one claims it.
func TestTwoFleetsDeriveOneTaskFromOneRedCheck(t *testing.T) {
	_, rs := clones(t, 2)
	pa, pb, wa, wb := newSigner("planner-a"), newSigner("planner-b"), newSigner("w-a"), newSigner("w-b")
	keys := keysOf(pa, pb, wa, wb)
	gap := Gap{Source: "check:ci@3f2a9c1", Title: "ci is red on 3f2a9c1"}
	ra, err := rs[0].Derive(pa, "check", []Gap{gap}, keys, 100)
	if err != nil {
		t.Fatal(err)
	}
	// Fleet b has not synced: it files too, and its ready loses to a's.
	rb, err := rs[1].Derive(pb, "check", []Gap{gap}, keys, 101)
	if err != nil {
		t.Fatal(err)
	}
	id := DerivedID(gap.Source)
	if len(ra.Readied) != 1 || ra.Readied[0] != id || len(rb.Readied) != 0 {
		t.Fatalf("readied a %v b %v, want only a's %s", ra.Readied, rb.Readied, id)
	}
	for _, r := range rs {
		if _, err := r.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	wins := make([]error, 2)
	for i, w := range []Signer{wa, wb} {
		wg.Add(1)
		go func(i int, w Signer) {
			defer wg.Done()
			_, wins[i] = rs[i].Claim(w, id, 300, 102, keys)
		}(i, w)
	}
	wg.Wait()
	if (wins[0] == nil) == (wins[1] == nil) {
		t.Fatalf("claims: a %v, b %v; want exactly one winner", wins[0], wins[1])
	}
	if _, err := rs[1].Sync(); err != nil {
		t.Fatal(err)
	}
	if n := len(stateOf(t, rs[1], keys).Tasks); n != 1 {
		t.Fatalf("%d tasks after both fleets derived one gap", n)
	}
}

// When an adapter stops reporting a gap, its derived task closes on that
// tick and leaves the ready queue; another adapter's tasks are untouched.
func TestDerivedTaskDisappearsWhenItsGapCloses(t *testing.T) {
	r := newRepo(t)
	p, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(p, w)
	red := Gap{Source: "check:ci@abc", Title: "red"}
	stale := Gap{Source: "pr-stale:42", Title: "stale"}
	if _, err := r.Derive(p, "check", []Gap{red}, keys, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Derive(p, "pr-stale", []Gap{stale}, keys, 100); err != nil {
		t.Fatal(err)
	}
	rep, err := r.Derive(p, "check", nil, keys, 160)
	if err != nil {
		t.Fatal(err)
	}
	id := DerivedID(red.Source)
	if len(rep.Closed) != 1 || rep.Closed[0] != id {
		t.Fatalf("closed %v, want %s", rep.Closed, id)
	}
	st := stateOf(t, r, keys)
	if st.Tasks[id].Closed == nil || st.Tasks[DerivedID(stale.Source)].Closed != nil {
		t.Fatal("closing check's gap closed the wrong tasks")
	}
	if _, err := r.Claim(w, id, 300, 161, keys); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a closed derived task was claimable: %v", err)
	}
	// A later tick neither reopens nor re-closes it.
	if rep, err := r.Derive(p, "check", nil, keys, 170); err != nil || len(rep.Closed)+len(rep.Readied) != 0 {
		t.Fatalf("second tick: %+v %v", rep, err)
	}
	// The same source reported again stays closed: a source names one gap
	// at one commit, so a regression is a new source and a new task.
	if rep, err := r.Derive(p, "check", []Gap{red}, keys, 175); err != nil || len(rep.Readied)+len(rep.Filed) != 0 {
		t.Fatalf("a closed task's source reopened it: %+v %v", rep, err)
	}
	if _, err := r.Derive(p, "check", []Gap{{Source: "pr-stale:9"}}, keys, 180); err == nil {
		t.Fatal("an adapter derived a source outside its prefix")
	}
}

// A filed task that set a TTL expires at it when it has no lease, no source
// and no activity; activity, a lease or a source each keep a task alive, and
// a task filed without a TTL never expires.
func TestFiledTaskExpiresAtItsTTL(t *testing.T) {
	r := newRepo(t)
	p, w, g := newSigner("planner"), newSigner("w1"), newSigner("gardener")
	keys := keysOf(p, w, g)
	for _, id := range []string{"idle", "busy", "held", "kept"} {
		ttl := int64(100)
		if id == "kept" {
			ttl = 0
		}
		mustAppend(t, r, p, Event{V: 1, Kind: KindFile, Task: id, TTL: ttl, Sections: map[string]string{"spec": id}}, 1000)
		if err := r.MakeReady(keys, p, id, "", 0, 1000); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Derive(p, "check", []Gap{{Source: "check:ci@x", Title: "red"}}, keys, 1000); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, r, w, Event{V: 1, Kind: KindEvidence, Task: "busy", Text: "still on it"}, 1050)
	if _, err := r.Claim(w, "held", 10000, 1001, keys); err != nil {
		t.Fatal(err)
	}
	if gone, err := r.Expire(g, keys, 1099); err != nil || len(gone) != 0 {
		t.Fatalf("expired before the TTL: %v %v", gone, err)
	}
	gone, err := r.Expire(g, keys, 1100)
	if err != nil || len(gone) != 1 || gone[0] != "idle" {
		t.Fatalf("at the TTL expired %v %v, want [idle]", gone, err)
	}
	if stateOf(t, r, keys).Tasks["idle"].Closed == nil || r.resolve(ReadyPrefix+"idle") != "" {
		t.Fatal("an expired task stayed open or ready")
	}
	// Much later: the derived task lives as long as its gap, the held one as
	// long as its claim, and one filed without a TTL never expires.
	gone, err = r.Expire(g, keys, 1000+365*24*3600)
	if err != nil || len(gone) != 1 || gone[0] != "busy" {
		t.Fatalf("far past the TTL expired %v %v, want [busy]", gone, err)
	}
}

// Refinement cancels a task: a planner closes it with a reason, it leaves the
// ready queue, and the reason stays in the record. A worker cannot close, a
// close needs a reason, and a closed task cannot be closed again.
func TestCloseCancelsATaskWithItsReason(t *testing.T) {
	f := newFleet(t, map[string][]string{"pm@justin": {RolePlanner}, "w1@justin": {RoleWorker}})
	pol := f.policy(t)
	pm, w := f.agents["pm@justin"], f.agents["w1@justin"]
	mustAppend(t, f.r, pm, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "x"}}, 100)
	if err := f.r.MakeReady(pol, pm, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Close(w, "t1", "wontdo", "not needed", pol, 110); !errors.Is(err, ErrRole) {
		t.Fatalf("a worker closed a task: %v", err)
	}
	if err := f.r.Close(pm, "t1", "wontdo", "  ", pol, 110); err == nil {
		t.Fatal("a close with no reason was accepted")
	}
	if err := f.r.Close(pm, "t1", "abandoned", "superseded by t2", pol, 111); err == nil {
		t.Fatal("a close with an unknown outcome was accepted")
	}
	if err := f.r.Close(pm, "t1", "duplicate", "superseded by t2", pol, 111); err != nil {
		t.Fatal(err)
	}
	st := stateOf(t, f.r, pol)
	if c := st.Tasks["t1"].Closed; c == nil || c.Text != "superseded by t2" || c.By != "pm@justin" || st.Tasks["t1"].ClosedAs != "duplicate" {
		t.Fatalf("closed %+v", c)
	}
	if f.r.resolve(ReadyPrefix+"t1") != "" {
		t.Fatal("a closed task stayed ready")
	}
	if err := f.r.Close(pm, "t1", "wontdo", "again", pol, 112); err == nil {
		t.Fatal("a closed task was closed twice")
	}
}

// The worker that filed a task may close it while nobody holds a lease on
// it, and the fold keeps that close. Another worker may not close it, and
// the filer may not while a live lease is held; an expired one does not
// count.
func TestTheFilerClosesItsOwnUnclaimedFilingAndNoOtherWorkerMay(t *testing.T) {
	f := newFleet(t, map[string][]string{"pm@justin": {RolePlanner}, "w1@justin": {RoleWorker}, "w2@justin": {RoleWorker}})
	pol := f.policy(t)
	pm, w1, w2 := f.agents["pm@justin"], f.agents["w1@justin"], f.agents["w2@justin"]
	for _, id := range []string{"t1", "t2"} {
		mustAppend(t, f.r, w1, Event{V: 1, Kind: KindFile, Task: id, Sections: map[string]string{"spec": "spec of " + id, "done-when": "- [ ] x"}}, 100)
		if err := f.r.MakeReady(pol, pm, id, "", 0, 100); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.r.Close(w2, "t1", "wontdo", "not mine", pol, 110); !errors.Is(err, ErrRole) {
		t.Fatalf("a worker closed another's filing: %v", err)
	}
	if err := f.r.Close(w1, "t1", "wontdo", "filed by mistake", pol, 111); err != nil {
		t.Fatalf("the filer could not close its unclaimed filing: %v", err)
	}
	st := stateOf(t, f.r, pol)
	if c := st.Tasks["t1"].Closed; c == nil || c.By != "w1@justin" {
		t.Fatalf("the fold dropped the filer's close: %+v, orphans %+v", c, st.Orphans)
	}
	if f.r.resolve(ReadyPrefix+"t1") != "" {
		t.Fatal("the filer's close left the task ready")
	}
	if _, err := f.r.Claim(w2, "t2", 60, 120, pol); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Close(w1, "t2", "wontdo", "filed by mistake", pol, 130); !errors.Is(err, ErrRole) {
		t.Fatalf("the filer closed a task another worker holds: %v", err)
	}
	if err := f.r.Close(w1, "t2", "wontdo", "filed by mistake", pol, 200); err != nil {
		t.Fatalf("an expired lease kept the filer from closing: %v", err)
	}
}
