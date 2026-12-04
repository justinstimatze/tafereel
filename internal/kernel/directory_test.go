package kernel

import (
	"strings"
	"testing"
)

// Only an agent holding the directory role writes the directory. Any other
// agent is refused at write, and a version it signs and pushes onto the ref
// by hand is skipped on read, leaving the last version that counts.
func TestADirectoryVersionFromAnAgentWithoutTheRoleDoesNotCount(t *testing.T) {
	f := newFleet(t, map[string][]string{"bridge@casey": {RoleDirectory}, "w1@casey": {RoleWorker}})
	pol := f.policy(t)
	if d, err := f.r.ReadDirectory(pol); err != nil || d != nil {
		t.Fatalf("an empty repo has a directory: %+v %v", d, err)
	}
	d := Directory{SyncedAt: 20, Entries: []DirectoryEntry{{ID: "robin", Name: "Robin Example", LinearName: "robin"}}}
	if _, err := f.r.WriteDirectory(f.agents["w1@casey"], d, pol, 20); err == nil || !strings.Contains(err.Error(), "directory role") {
		t.Fatalf("a worker wrote the directory: %v", err)
	}
	if _, err := f.r.WriteDirectory(f.agents["bridge@casey"], d, pol, 21); err != nil {
		t.Fatal(err)
	}
	parent := f.r.resolve(DirectoryRef)
	blob, _ := f.r.git(`{"v":1,"synced_at":22,"entries":[{"id":"mallory"}]}`, "hash-object", "-w", "--stdin")
	tree, _ := f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tdirectory.json\n", "mktree")
	forged, err := f.r.signedCommit(f.agents["w1@casey"], strings.TrimSpace(tree), parent, "x\n", 22)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.git("", "update-ref", DirectoryRef, forged, parent); err != nil {
		t.Fatal(err)
	}
	got, err := f.r.ReadDirectory(pol)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Entry("mallory"); ok || got.By != "bridge@casey" {
		t.Fatalf("the forged version counts: by %s, %+v", got.By, got.Entries)
	}
	if e, ok := got.Entry("robin"); !ok || e.Name != "Robin Example" {
		t.Fatalf("the bridge's version is gone: %+v", got.Entries)
	}
	// The bridge's next version builds on the forged tip and counts.
	if _, err := f.r.WriteDirectory(f.agents["bridge@casey"], Directory{SyncedAt: 23, Entries: []DirectoryEntry{{ID: "ana"}}}, pol, 23); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.r.ReadDirectory(pol); got == nil || got.At != 23 {
		t.Fatalf("the newer version does not count: %+v", got)
	}
}

// A version a newer build wrote, carrying a field unknown here, still
// counts: its known fields are read and the rest named.
func TestADirectoryVersionWithAFieldThisBuildDoesNotKnowStillCounts(t *testing.T) {
	f := newFleet(t, map[string][]string{"bridge@casey": {RoleDirectory}})
	pol := f.policy(t)
	blob, _ := f.r.git(`{"v":1,"synced_at":20,"source":"github","entries":[{"id":"robin","team":"x"}]}`, "hash-object", "-w", "--stdin")
	tree, _ := f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tdirectory.json\n", "mktree")
	oid, err := f.r.signedCommit(f.agents["bridge@casey"], strings.TrimSpace(tree), "", "x\n", 20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.git("", "update-ref", DirectoryRef, oid); err != nil {
		t.Fatal(err)
	}
	d, err := f.r.ReadDirectory(pol)
	if err != nil || d == nil {
		t.Fatalf("%+v %v", d, err)
	}
	if _, ok := d.Entry("robin"); !ok || strings.Join(d.Unknown, ",") != "source" {
		t.Fatalf("entries %+v, unknown %v", d.Entries, d.Unknown)
	}
}

// The nearest ids are those the wanted id is a prefix of or within two
// edits of, by id or by another name, nearest first.
func TestNearestIDsMatchByPrefixOrTwoEditsOnIdOrName(t *testing.T) {
	ids := []string{"anabel", "kit", "roberta", "robin", "zed"}
	names := map[string][]string{"roberta": {"Roberta Example"}, "zed": {"Zedd"}}
	got := strings.Join(NearestIDs("rbin", ids, names, 3), "|")
	if got != "robin" {
		t.Fatalf("rbin: %s", got)
	}
	if got := strings.Join(NearestIDs("Rob", ids, names, 3), "|"); got != "roberta (Roberta Example)|robin" {
		t.Fatalf("Rob: %s", got)
	}
	if got := strings.Join(NearestIDs("ana", ids, names, 3), "|"); got != "anabel" {
		t.Fatalf("ana: %s", got)
	}
	if got := strings.Join(NearestIDs("zedd", ids, names, 3), "|"); got != "zed (Zedd)" {
		t.Fatalf("zedd: %s", got)
	}
}
