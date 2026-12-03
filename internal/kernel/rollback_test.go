package kernel

import (
	"crypto/ed25519"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// onRemote runs git in the bare remote, the way someone holding only push
// access to it could.
func onRemote(t *testing.T, origin string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", origin}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// unsignedMerge writes, in the remote, a commit no key signed whose first
// parent is first and second parent second, with first's tree.
func unsignedMerge(t *testing.T, origin, first, second string) string {
	t.Helper()
	tree := onRemote(t, origin, "rev-parse", first+"^{tree}")
	cmd := exec.Command("git", "-C", origin, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader("tree " + tree + "\nparent " + first + "\nparent " + second +
		"\nauthor x <x> 1 +0000\ncommitter x <x> 1 +0000\n\nmerge\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func mustRollBack(t *testing.T, r Repo, refs ...string) {
	t.Helper()
	_, err := r.Sync()
	if !errors.Is(err, ErrRolledBack) {
		t.Fatalf("sync after the rollback: %v, want ErrRolledBack", err)
	}
	for _, ref := range refs {
		if !strings.Contains(err.Error(), ref) {
			t.Errorf("sync did not name %s: %v", ref, err)
		}
	}
}

// Someone with push access resets the remote's policy to an older signed
// version, one that still delegates an agent since revoked. A clone that had
// read the newer version refuses the reset, names it on every sync, and the
// agent stays revoked there.
func TestAPolicyResetToAnOlderSignedVersionIsRefusedAndTheRevokedAgentStaysRevoked(t *testing.T) {
	origin, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	justin, x := newSigner("justin"), newSigner("x@justin")
	roots := []ed25519.PublicKey{justin.Key.Public().(ed25519.PublicKey)}
	doc := PolicyDoc{V: 1, People: map[string]string{"justin": pubOf(justin)},
		Agents: map[string]Delegation{"x@justin": {Key: pubOf(x), Roles: []string{RoleWorker}}}}
	v1, err := a.WritePolicy(justin, doc, roots, 10)
	if err != nil {
		t.Fatal(err)
	}
	doc.Agents = map[string]Delegation{}
	if _, err := a.WritePolicy(justin, doc, roots, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	revoked := func() {
		t.Helper()
		p, err := b.LoadPolicy(roots)
		if err != nil {
			t.Fatal(err)
		}
		if p.Can("x@justin", RoleWorker, 30) {
			t.Fatalf("the revoked agent works again under policy %s", p.OID)
		}
	}
	revoked()
	onRemote(t, origin, "update-ref", PolicyRef, v1)
	mustRollBack(t, b, PolicyRef)
	revoked()
	mustRollBack(t, b, PolicyRef) // named again, not only once
	revoked()
}

// An objective reset to an older version with a bigger budget, or moved onto
// an unsigned merge whose first parent is that older version (a reader takes
// the newest signed version along first parents), is refused: the budget
// stays the one this clone last read.
func TestAnObjectiveRolledBackToABiggerBudgetIsRefused(t *testing.T) {
	origin, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	justin := newSigner("justin")
	roots := []ed25519.PublicKey{justin.Key.Public().(ed25519.PublicKey)}
	if _, err := a.WritePolicy(justin, PolicyDoc{V: 1, People: map[string]string{"justin": pubOf(justin)}, Agents: map[string]Delegation{}}, roots, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := a.LoadPolicy(roots)
	if err != nil {
		t.Fatal(err)
	}
	big, err := a.WriteObjective(justin, "ship", Objective{V: 1, Title: "ship", Budget: 10}, pol, 20)
	if err != nil {
		t.Fatal(err)
	}
	small, err := a.WriteObjective(justin, "ship", Objective{V: 1, Title: "ship", Budget: 2}, pol, 30)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	budget := func() int {
		t.Helper()
		objs, err := b.Objectives(pol)
		if err != nil {
			t.Fatal(err)
		}
		return objs["ship"].Budget
	}
	if got := budget(); got != 2 {
		t.Fatalf("budget before the rollback: %d", got)
	}
	ref := ObjectivePrefix + "ship"
	onRemote(t, origin, "update-ref", ref, big)
	mustRollBack(t, b, ref)
	if got := budget(); got != 2 {
		t.Fatalf("budget after a reset: %d, want 2", got)
	}
	onRemote(t, origin, "update-ref", ref, unsignedMerge(t, origin, big, small))
	mustRollBack(t, b, ref)
	if got := budget(); got != 2 {
		t.Fatalf("budget after an unsigned merge onto the old version: %d, want 2", got)
	}
	// Deleted outright, it is kept, and named on every sync after the
	// mirror has forgotten it too.
	onRemote(t, origin, "update-ref", "-d", ref)
	mustRollBack(t, b, ref)
	mustRollBack(t, b, ref)
	if got := budget(); got != 2 {
		t.Fatalf("budget after a deletion: %d, want 2", got)
	}
}

// A lane, a claim and a done marker deleted on the remote, with nothing
// written past them, stay in the clone and every sync says so; the lane is
// pushed back by the clone's next flush. A claim a transition superseded is
// still deleted as before.
func TestALaneClaimOrDoneRefDeletedOnTheRemoteStaysInTheCloneAndTheSyncSaysSo(t *testing.T) {
	origin, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner, w, v := newSigner("planner"), newSigner("w1"), newSigner("v1")
	keys := keysOf(planner, w, v)
	for _, task := range []string{"t1", "t2"} {
		if _, err := a.Append(planner, 0, Event{V: 1, Kind: KindFile, Task: task,
			Sections: map[string]string{"spec": "s", "done-when": "- [x] shipped · pr:12"}}, 100); err != nil {
			t.Fatal(err)
		}
		if err := a.MakeReady(keys, planner, task, "", 0, 101); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Claim(w, "t1", 300, 102, keys); err != nil {
		t.Fatal(err)
	}
	st, _, err := NewReader(a, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Verify(v, "t2", st, 103, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	lane := LanePrefix + "planner/0"
	gone := []string{ClaimPrefix + "t1", DonePrefix + "t2", lane}
	held := map[string]string{}
	for _, ref := range gone {
		if held[ref] = b.resolve(ref); held[ref] == "" {
			t.Fatalf("b never had %s", ref)
		}
		onRemote(t, origin, "update-ref", "-d", ref)
	}
	mustRollBack(t, b, gone...)
	for _, ref := range gone {
		if got := b.resolve(ref); got != held[ref] {
			t.Errorf("%s: %q after the sync, want it kept at %s", ref, got, held[ref])
		}
	}
	st, _, err = NewReader(b, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks["t2"].Done == nil {
		t.Fatal("a done ref deleted on the remote undid Done in the clone")
	}
	// The next sync flushes the kept lane back; the claim and the done marker
	// are still named.
	_, err = b.Sync()
	if !errors.Is(err, ErrRolledBack) || !strings.Contains(err.Error(), ClaimPrefix+"t1") || !strings.Contains(err.Error(), DonePrefix+"t2") {
		t.Fatalf("second sync: %v", err)
	}
	if strings.Contains(err.Error(), lane) || onRemote(t, origin, "rev-parse", lane) != held[lane] {
		t.Fatalf("the lane was not pushed back: %v", err)
	}
	// Restored on the remote, nothing is named any more.
	for _, ref := range gone[:2] {
		onRemote(t, origin, "update-ref", ref, held[ref])
	}
	if _, err := b.Sync(); err != nil {
		t.Fatalf("sync after the remote was restored: %v", err)
	}
	// A release supersedes the claim: that deletion still applies.
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := a.Release(w, "t1", "done for now", 104, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatalf("sync after a release: %v", err)
	}
	if b.resolve(ClaimPrefix+"t1") != "" {
		t.Fatal("a released claim stayed in the clone")
	}
}

// A lane the remote moved back by some events is kept whole here, named by
// the sync, and pushed back again by the clone's next flush.
func TestALaneRewoundOnTheRemoteIsNamedAndPushedBack(t *testing.T) {
	origin, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	planner := newSigner("planner")
	for i := int64(0); i < 3; i++ {
		if _, err := a.Append(planner, 0, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100+i); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	lane := LanePrefix + "planner/0"
	tip := b.resolve(lane)
	onRemote(t, origin, "update-ref", lane, tip+"~2")
	mustRollBack(t, b, lane)
	if b.resolve(lane) != tip {
		t.Fatal("the clone took the rewound lane")
	}
	if _, err := b.Sync(); err != nil {
		t.Fatalf("the sync after the flush: %v", err)
	}
	if onRemote(t, origin, "rev-parse", lane) != tip {
		t.Fatal("the next flush did not push the lane back")
	}
}
