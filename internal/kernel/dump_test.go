package kernel

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// dumpFixture is a workspace with a policy, an objective, a filed and
// patched task with a comment, one task claimed and Done, and one event
// whose text was redacted.
func dumpFixture(t *testing.T) (*fleet, *Policy) {
	t.Helper()
	f := newFleet(t, map[string][]string{"p1@justin": {RolePlanner}, "w1@justin": {RoleWorker}})
	f.agents["me@justin"] = newSigner("me@justin")
	doc := f.policy(t).Doc
	doc.Agents["me@justin"] = Delegation{Key: pubOf(f.agents["me@justin"]), Personal: true}
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 12); err != nil {
		t.Fatal(err)
	}
	pol := f.policy(t)
	p, w, me := f.agents["p1@justin"], f.agents["w1@justin"], f.agents["me@justin"]
	if _, err := f.r.WriteObjective(f.people["justin"], "o1", Objective{V: 1, Title: "ship"}, pol, 13); err != nil {
		t.Fatal(err)
	}
	spec := Event{Kind: KindFile, Task: "t1", Objective: "o1", Sections: map[string]string{"spec": "s", "done-when": "- [x] it works · commit:abc1234"}}
	mustAppend(t, f.r, p, spec, 20)
	mustAppend(t, f.r, p, Event{Kind: KindFile, Task: "t2", Objective: "o1", Sections: map[string]string{"spec": "second"}}, 21)
	gone := mustAppend(t, f.r, p, Event{Kind: KindComment, Task: "t2", Text: "an address to erase"}, 22)
	mustAppend(t, f.r, p, Event{Kind: KindComment, Task: "t2", Text: "a comment that stays"}, 23)
	if err := f.r.MakeReady(pol, p, "t1", "o1", 1, 24); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Claim(w, "t1", 300, 25, pol); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Verify(w, "t1", stateOf(t, f.r, pol), 26, pol); err != nil {
		t.Fatal(err)
	}
	evs, _ := read(t, f.r, keysOf(p, w, me))
	if _, err := f.r.Redact(me, 0, eventWithID(t, evs, gone), 27); err != nil {
		t.Fatal(err)
	}
	return f, pol
}

// A dump restored into an empty workspace gives the same refs, the same
// objects and the same folded state, with every signature still checking;
// the redacted text is not in the dump.
func TestADumpRestoresTheSameWorkspaceAndLeavesRedactedTextOut(t *testing.T) {
	f, pol := dumpFixture(t)
	var dump bytes.Buffer
	objects, refs, err := f.r.Dump(&dump)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dump.String(), "an address to erase") {
		t.Fatal("the dump holds redacted text")
	}
	if !strings.Contains(dump.String(), "a comment that stays") || !strings.Contains(dump.String(), `"type":"commit"`) {
		t.Fatal("the dump lacks what it should hold, readable")
	}
	to := newRepo(t)
	gotObjects, gotRefs, err := to.Restore(bytes.NewReader(dump.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if gotObjects != objects || gotRefs != refs {
		t.Fatalf("restored %d objects and %d refs, dumped %d and %d", gotObjects, gotRefs, objects, refs)
	}
	before, beforeHash, _ := f.r.Tips("refs/tafereel/")
	after, afterHash, _ := to.Tips("refs/tafereel/")
	if beforeHash != afterHash || len(before) != len(after) {
		t.Fatalf("refs differ after restore: %d against %d", len(after), len(before))
	}
	restoredPol, err := to.LoadPolicy(f.roots)
	if err != nil {
		t.Fatal(err)
	}
	want, wantDropped, err := NewReader(f.r, pol).Read()
	if err != nil {
		t.Fatal(err)
	}
	got, gotDropped, err := NewReader(to, restoredPol).Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(gotDropped) != 0 {
		t.Fatalf("restored events fail their checks: %v", gotDropped)
	}
	if stateBytes(t, got, gotDropped) != stateBytes(t, want, wantDropped) {
		t.Fatal("the restored workspace folds to a different state")
	}
	if got.Tasks["t1"].Done == nil {
		t.Fatal("the restored workspace lost t1's Done")
	}
}

// A restore refuses a dump whose object does not hash to its oid, and a
// workspace that already has refs; in both cases it writes no ref.
func TestARestoreRefusesAnAlteredDumpAndANonEmptyWorkspace(t *testing.T) {
	f, _ := dumpFixture(t)
	var dump bytes.Buffer
	if _, _, err := f.r.Dump(&dump); err != nil {
		t.Fatal(err)
	}
	altered := strings.Replace(dump.String(), "a comment that stays", "a comment that was changed", 1)
	to := newRepo(t)
	if _, _, err := to.Restore(strings.NewReader(altered)); err == nil || !strings.Contains(err.Error(), "altered") {
		t.Fatalf("restoring an altered dump: %v", err)
	}
	if tips, _, _ := to.Tips("refs/tafereel/"); len(tips) != 0 {
		t.Fatalf("a refused restore wrote refs: %v", tips)
	}
	headless := dump.String()[strings.Index(dump.String(), "\n")+1:]
	if _, _, err := newRepo(t).Restore(strings.NewReader(headless)); err == nil || !strings.Contains(err.Error(), "not a "+DumpFormat) {
		t.Fatalf("restoring lines with no header: %v", err)
	}
	foreign := dump.String() + `{"ref":"refs/heads/main","oid":"` + strings.Repeat("a", 40) + `"}` + "\n"
	if _, _, err := newRepo(t).Restore(strings.NewReader(foreign)); err == nil || !strings.Contains(err.Error(), "not a tafereel ref") {
		t.Fatalf("restoring a ref outside refs/tafereel/: %v", err)
	}
	// A ref name that would add a line to restore's update-ref transaction,
	// or that git reads specially, is refused before anything is written.
	oid := strings.Repeat("a", 40)
	for _, ref := range []string{
		"refs/tafereel/x " + oid + "\ncreate refs/heads/evil",
		"refs/tafereel/x\tcreate", "refs/tafereel/../heads/main", "refs/tafereel/a..b",
		"refs/tafereel/x.lock", "refs/tafereel/.hidden", "refs/tafereel/x/", "refs/tafereel//x",
		"refs/tafereel/x@{1}", "refs/tafereel/", "refs/tafereel/x.",
	} {
		line, _ := json.Marshal(DumpLine{Ref: ref, OID: oid})
		to := newRepo(t)
		if _, _, err := to.Restore(strings.NewReader(dump.String() + string(line) + "\n")); err == nil || !strings.Contains(err.Error(), "not a tafereel ref") {
			t.Errorf("restoring ref %q: %v", ref, err)
		}
		if tips, _, _ := to.Tips("refs/"); len(tips) != 0 {
			t.Errorf("restoring ref %q wrote %v", ref, tips)
		}
	}
	if _, _, err := f.r.Restore(bytes.NewReader(dump.Bytes())); err == nil || !strings.Contains(err.Error(), "empty one") {
		t.Fatalf("restoring over a workspace: %v", err)
	}
}
