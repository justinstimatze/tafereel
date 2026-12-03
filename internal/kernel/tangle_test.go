package kernel

import (
	"strings"
	"testing"
)

// Two fleets whose live leases declare a scope in common each get one
// tangle, once: no claim moving, a renew, or a lease of the same fleet
// raises another, and an expired lease raises none. A new claim (a new
// epoch) on either side is a new tangle.
func TestOverlappingScopesFromTwoFleetsRaiseOneTangleEachOnceUntilALeaseChanges(t *testing.T) {
	r := newRepo(t)
	p, a, c, b := newSigner("planner"), newSigner("a@one"), newSigner("c@one"), newSigner("b@two")
	keys := keysOf(p, a, c, b)
	for _, id := range []string{"t1", "t2", "t3", "t4"} {
		mustAppend(t, r, p, Event{Kind: KindFile, Task: id, Sections: map[string]string{"spec": id}}, 90)
		if err := r.MakeReady(keysOf(p), p, id, "", 0, 95); err != nil {
			t.Fatal(err)
		}
	}
	tips := func() map[string]string {
		m, _, err := r.Tips("refs/tafereel/")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	raised := func(old, now map[string]string, fleet string, at int64) []Tangle {
		ts, err := r.NewTangles(old, now, fleet, keys, at)
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	claim := func(s Signer, id string, ttl, at int64, scopes ...string) {
		if _, err := r.Claim(s, id, ttl, at, keys, scopes...); err != nil {
			t.Fatalf("claim %s: %v", id, err)
		}
	}
	before := tips()
	claim(a, "t1", 300, 100, "route:/pay", "table:users")
	claim(b, "t2", 60, 100, "table:users")
	claim(c, "t3", 60, 100, "route:/pay", "table:users") // a's fleet: no tangle with a
	claim(b, "t4", 10, 100, "route:/pay")                // expired by 120
	after := tips()

	// c and b share table:users too, so fleet one sees two tangles, each
	// once; t4's lapsed lease raises none.
	for _, fleet := range []string{"one", "two"} {
		ts := raised(before, after, fleet, 120)
		if len(ts) != 2 || ts[0].A.Task != "t1" || ts[0].B.Task != "t2" || ts[1].A.Task != "t2" || ts[1].B.Task != "t3" ||
			len(ts[0].Scopes) != 1 || ts[0].Scopes[0] != "table:users" {
			t.Fatalf("fleet %s: %+v", fleet, ts)
		}
	}
	if ts := raised(before, after, "three", 120); len(ts) != 0 {
		t.Fatalf("a fleet in neither lease was raised %+v", ts)
	}
	if ts := raised(after, after, "one", 120); len(ts) != 0 {
		t.Fatalf("raised again with nothing moved: %+v", ts)
	}
	// b renews past the old lease's expiry: same epoch, nothing raised.
	if _, err := r.Renew(b, "t2", 200, 150, keys); err != nil {
		t.Fatal(err)
	}
	renewed := tips()
	if ts := raised(after, renewed, "one", 200); len(ts) != 0 {
		t.Fatalf("a renew raised %+v", ts)
	}
	// b gives t2 back and takes it again: a new epoch is a new tangle.
	if err := r.Release(b, "t2", "back", 210, keys); err != nil {
		t.Fatal(err)
	}
	claim(b, "t2", 600, 211, "table:users")
	if _, err := r.Renew(a, "t1", 600, 211, keys); err != nil {
		t.Fatal(err)
	}
	again := tips()
	ts := raised(renewed, again, "two", 220)
	if len(ts) != 1 || ts[0].A.Task != "t1" || ts[0].B.Epoch != 2 {
		t.Fatalf("a new claim raised %+v", ts)
	}
}

// A fleet whose lease ended before the other fleet looked still reaches it:
// the released claim stays on its task's head, so the other fleet's next
// check raises the tangle once. A claim that began after the other ended
// overlapped nothing and raises none.
func TestATangleReachesTheOtherFleetAfterTheFirstReleasesOnce(t *testing.T) {
	r := newRepo(t)
	p, a, b := newSigner("planner"), newSigner("a@one"), newSigner("b@two")
	keys := keysOf(p, a, b)
	for _, id := range []string{"t1", "t2", "t3"} {
		mustAppend(t, r, p, Event{Kind: KindFile, Task: id, Sections: map[string]string{"spec": id}}, 90)
		if err := r.MakeReady(keysOf(p), p, id, "", 0, 95); err != nil {
			t.Fatal(err)
		}
	}
	tips := func() map[string]string {
		m, _, err := r.Tips(TangleRefs...)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	raised := func(old, now map[string]string, fleet string, at int64) []Tangle {
		ts, err := r.NewTangles(old, now, fleet, keys, at)
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	if _, err := r.Claim(b, "t2", 600, 100, keys, "table:users"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Renew(b, "t2", 600, 105, keys); err != nil {
		t.Fatal(err)
	}
	seenByTwo := tips()
	if _, err := r.Claim(a, "t1", 600, 110, keys, "table:users"); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(a, "t1", "done", 120, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(a, "t3", 600, 130, keys, "table:users"); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(a, "t3", "done", 140, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Renew(b, "t2", 600, 145, keys); err != nil {
		t.Fatal(err)
	}
	later := tips()
	ts := raised(seenByTwo, later, "two", 150)
	if len(ts) != 2 || ts[0].A.Task != "t1" || ts[0].B.Task != "t2" || ts[1].A.Task != "t2" || ts[1].B.Task != "t3" {
		t.Fatalf("fleet two after one released: %+v", ts)
	}
	if ts := raised(later, later, "two", 150); len(ts) != 0 {
		t.Fatalf("raised again: %+v", ts)
	}
	if ts := raised(seenByTwo, later, "three", 150); len(ts) != 0 {
		t.Fatalf("a fleet in neither lease was raised %+v", ts)
	}
	// Both live when two looked, then a renewed and released: already shown,
	// not again.
	if _, err := r.Claim(a, "t1", 600, 150, keys, "table:users"); err != nil {
		t.Fatal(err)
	}
	both := tips()
	if ts := raised(later, both, "two", 151); len(ts) != 1 || ts[0].A.Epoch != 2 {
		t.Fatalf("a live overlap: %+v", ts)
	}
	if _, err := r.Renew(a, "t1", 600, 152, keys); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(a, "t1", "done", 152, keys); err != nil {
		t.Fatal(err)
	}
	if ts := raised(both, tips(), "two", 153); len(ts) != 0 {
		t.Fatalf("a release raised a tangle already shown: %+v", ts)
	}

	// b's lease began after a's on t4 ended: they never overlapped.
	mustAppend(t, r, p, Event{Kind: KindFile, Task: "t4", Sections: map[string]string{"spec": "t4"}}, 160)
	mustAppend(t, r, p, Event{Kind: KindFile, Task: "t5", Sections: map[string]string{"spec": "t5"}}, 160)
	for _, id := range []string{"t4", "t5"} {
		if err := r.MakeReady(keysOf(p), p, id, "", 0, 161); err != nil {
			t.Fatal(err)
		}
	}
	quiet := tips()
	if _, err := r.Claim(a, "t4", 600, 170, keys, "route:/pay"); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(a, "t4", "done", 175, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(b, "t5", 600, 180, keys, "route:/pay"); err != nil {
		t.Fatal(err)
	}
	if ts := raised(quiet, tips(), "two", 190); len(ts) != 0 {
		t.Fatalf("leases that never overlapped raised %+v", ts)
	}
}

// A lease taken with no scopes (as next takes one) that declares them on a
// renew raises the tangle at the other fleet's next pulse, once.
func TestScopesDeclaredOnRenewRaiseATangleAtTheNextPulse(t *testing.T) {
	r := newRepo(t)
	p, a, b := newSigner("planner"), newSigner("a@one"), newSigner("b@two")
	keys := keysOf(p, a, b)
	for _, id := range []string{"t1", "t2"} {
		mustAppend(t, r, p, Event{Kind: KindFile, Task: id, Sections: map[string]string{"spec": id}}, 90)
		if err := r.MakeReady(keysOf(p), p, id, "", 0, 95); err != nil {
			t.Fatal(err)
		}
	}
	tips := func() map[string]string {
		m, _, err := r.Tips("refs/tafereel/")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if _, err := r.Claim(a, "t1", 600, 100, keys, "table:users"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(b, "t2", 600, 100, keys); err != nil {
		t.Fatal(err)
	}
	before := tips()
	if ts, err := r.NewTangles(nil, before, "one", keys, 110); err != nil || len(ts) != 0 {
		t.Fatalf("a lease with no scopes raised %+v (%v)", ts, err)
	}
	if _, err := r.RenewWith(b, "t2", 600, 120, keys, "", []string{"table:users"}); err != nil {
		t.Fatal(err)
	}
	after := tips()
	ts, err := r.NewTangles(before, after, "one", keys, 130)
	if err != nil || len(ts) != 1 || ts[0].A.Task != "t1" || ts[0].B.Task != "t2" || len(ts[0].Scopes) != 1 || ts[0].Scopes[0] != "table:users" {
		t.Fatalf("a scope declared on renew raised %+v (%v)", ts, err)
	}
	if _, err := r.RenewWith(b, "t2", 600, 140, keys, "", []string{"table:users"}); err != nil {
		t.Fatal(err)
	}
	if ts, err := r.NewTangles(after, tips(), "one", keys, 150); err != nil || len(ts) != 0 {
		t.Fatalf("the same tangle was raised again %+v (%v)", ts, err)
	}
}

// Renew adds scopes to the lease's own in the order first declared, never
// twice, and a renew that names none, or other ones, keeps every earlier
// scope.
func TestRenewAddsScopesAndNeverDropsOnes(t *testing.T) {
	r := newRepo(t)
	p, a := newSigner("planner"), newSigner("a@one")
	keys := keysOf(p, a)
	mustAppend(t, r, p, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "t1"}}, 90)
	if err := r.MakeReady(keysOf(p), p, "t1", "", 0, 95); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(a, "t1", 600, 100, keys, "route:/pay"); err != nil {
		t.Fatal(err)
	}
	steps := [][]string{{"table:users", "route:/pay"}, nil, {"fn:Charge"}}
	for i, sc := range steps {
		if _, err := r.RenewWith(a, "t1", 600, int64(110+i), keys, "", sc); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.LeaseOf("t1", keys)
	if err != nil || l == nil {
		t.Fatalf("lease: %v %v", l, err)
	}
	if got := strings.Join(l.Scopes, ","); got != "route:/pay,table:users,fn:Charge" {
		t.Fatalf("scopes after three renews: %s", got)
	}
	if _, err := r.RenewWith(a, "t1", 600, 120, keys, "", []string{" padded"}); err == nil {
		t.Fatal("a scope with surrounding space was taken on renew")
	}
}
