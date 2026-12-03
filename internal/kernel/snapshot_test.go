package kernel

import (
	"crypto/ed25519"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

func snapFixture(t *testing.T) (Repo, Keys, Signer) {
	t.Helper()
	r := newRepo(t)
	planner, w := newSigner("planner"), newSigner("w1")
	keys := keysOf(planner, w)
	for _, id := range []string{"t1", "t2", "t3"} {
		mustAppend(t, r, planner, Event{Kind: KindFile, Task: id, Sections: map[string]string{"spec": "s " + id}}, 10)
	}
	if err := r.MakeReady(keys, planner, "t1", "", 0, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(w, "t1", 300, 21, keys); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, r, w, Event{Kind: KindEvidence, Task: "t1", Text: "ran it"}, 22)
	return r, keys, w
}

func stateBytes(t *testing.T, st *State, d []Dropped) string {
	t.Helper()
	b, err := json.Marshal(struct {
		S *State
		A []Act
		D []Dropped
	}{st, st.Activity, d})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A fresh process reading an unchanged workspace loads the last fold and
// reads no object; the state, activity and dropped events are the same
// bytes. A new event, a different authority, or a different binary each
// make it fold again.
func TestSnapshotServesOnlyTheExactWorkspaceAuthorityAndBinary(t *testing.T) {
	r, keys, w := snapFixture(t)
	st, d, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	want := stateBytes(t, st, d)
	forgetVerified()
	fresh := NewReader(r, keys)
	st2, d2, err := fresh.Read()
	if err != nil || fresh.CommitsRead != 0 {
		t.Fatalf("unchanged workspace read %d commits, %v", fresh.CommitsRead, err)
	}
	if got := stateBytes(t, st2, d2); got != want || st2.Tip != st.Tip {
		t.Fatalf("snapshot differs from the fold:\n%s\n%s", got, want)
	}

	other := keysOf(newSigner("planner"), newSigner("w1"), newSigner("x"))
	for k, v := range keys {
		other[k] = v
	}
	if rd := NewReader(r, other); func() bool { rd.Read(); return rd.CommitsRead == 0 }() {
		t.Fatal("a snapshot judged under other keys was served")
	}
	NewReader(r, keys).Read() // the snapshot is keys' again
	old := FoldID
	FoldID = "another build"
	rd := NewReader(r, keys)
	rd.Read()
	FoldID = old
	if rd.CommitsRead == 0 {
		t.Fatal("another binary's snapshot was served")
	}

	if rd := NewReader(r, keys); func() bool { rd.Read(); return rd.CommitsRead == 0 }() {
		t.Fatal("the other build's snapshot was served back to this one")
	}
	if rd := NewReader(r, keys); func() bool { rd.Read(); return rd.CommitsRead != 0 }() {
		t.Fatal("this build's own snapshot was not served")
	}
	mustAppend(t, r, w, Event{Kind: KindHandoff, Task: "t2", Text: "new"}, 30)
	st3, _, err := NewReader(r, keys).Read()
	if err != nil || len(st3.Tasks["t2"].Handoffs) != 1 {
		t.Fatalf("a new event was missed behind the snapshot: %+v %v", st3.Tasks["t2"], err)
	}
}

// Signatures checked once are not checked again by a later process, for
// events and lease markers alike; but a verdict belongs to the key that
// made it, so the same commits read under a different key for their agent
// are still refused.
func TestVerdictsSaveRechecksButNeverOutliveTheKey(t *testing.T) {
	r, keys, _ := snapFixture(t)
	if _, _, err := NewReader(r, keys).Read(); err != nil {
		t.Fatal(err)
	}
	os.Remove(r.snapshotPath())
	forgetVerified()
	before := atomic.LoadInt64(&SignatureChecks)
	st, _, err := NewReader(r, keys).Read()
	if err != nil || len(st.Tasks) != 3 {
		t.Fatalf("%v %d", err, len(st.Tasks))
	}
	if n := atomic.LoadInt64(&SignatureChecks) - before; n != 0 {
		t.Fatalf("a fresh process re-checked %d signatures", n)
	}

	os.Remove(r.snapshotPath())
	forgetVerified()
	impostor := Keys{}
	for k, v := range keys {
		impostor[k] = v
	}
	impostor["w1"] = newSigner("not-w1").Key.Public().(ed25519.PublicKey)
	_, dropped, err := NewReader(r, impostor).Read()
	refused := 0
	if err != nil && strings.Contains(err.Error(), `signature does not verify for "w1"`) {
		refused++ // w1's lease marker, refused outright
	} else if err != nil {
		t.Fatal(err)
	}
	for _, d := range dropped {
		if strings.Contains(d.Reason, "not \"w1\"'s") {
			refused++
		}
	}
	if refused == 0 {
		t.Fatalf("w1's events passed under another key on the strength of old verdicts: %+v", dropped)
	}
}

// A torn or foreign line in the verdict file is skipped, never trusted.
func TestATornVerdictLineIsIgnored(t *testing.T) {
	r, keys, _ := snapFixture(t)
	NewReader(r, keys).Read()
	b, _ := os.ReadFile(r.verified().path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	torn := lines[0] + "\n" + lines[1][:30] + "\n" + "zz" + lines[1][2:] + "\n"
	os.WriteFile(r.verified().path, []byte(torn), 0o600)
	forgetVerified()
	v := r.verified()
	v.mu.Lock()
	v.load()
	n := len(v.ok)
	v.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d verdicts loaded from torn lines", n)
	}
}

// Revoking a role moves the tip vector, so the next process folds again,
// and drops the revoked agent's authority without re-checking a single
// signature: every verdict it needs is already on record.
func TestRevokingARoleRefoldsWithoutRecheckingSignatures(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w1@justin": {RoleWorker}, "v1@justin": {RoleVerifier}})
	p := f.strict(t) // a verifier demoted to worker no longer counts
	r, A := f.r, f.agents
	fid := mustAppend(t, r, A["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] a"}}, 100)
	r.MakeReady(p, A["plan@justin"], "t1", "", 0, 101)
	l, _ := r.Claim(A["w1@justin"], "t1", 600, 102, p)
	mustAppend(t, r, A["w1@justin"], Event{Kind: KindPatch, Task: "t1", Section: "done-when", Base: fid, Fence: l.Epoch, Text: "- [x] a · run:x-1"}, 103)
	r.Release(A["w1@justin"], "t1", "done", 104, p)
	st, _, _ := NewReader(r, p).Read()
	if err := r.Verify(A["v1@justin"], "t1", st, 105, p); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := NewReader(r, p).Read(); st.Tasks["t1"].Done == nil {
		t.Fatal("not done before the revoke")
	}
	doc := p.Doc
	doc.Agents = copyAgents(p.Doc.Agents)
	d := doc.Agents["v1@justin"]
	d.Roles = []string{RoleWorker}
	doc.Agents["v1@justin"] = d
	if _, err := r.WritePolicy(f.people["justin"], doc, f.roots, 106); err != nil {
		t.Fatal(err)
	}
	forgetVerified()
	before := atomic.LoadInt64(&SignatureChecks)
	rd := NewReader(r, f.policy(t))
	st2, _, err := rd.Read()
	if err != nil {
		t.Fatal(err)
	}
	if rd.CommitsRead == 0 {
		t.Fatal("the revoke was served from the old snapshot")
	}
	if st2.Tasks["t1"].Done != nil {
		t.Fatal("the revoked verifier's Done still counts")
	}
	if n := atomic.LoadInt64(&SignatureChecks) - before; n != 0 {
		t.Fatalf("the revoke re-checked %d signatures", n)
	}
}

// An open-only read of an unchanged workspace loads only the open tasks'
// file: Done and closed tasks are left out and counted, overall and per
// objective. A full read of the same snapshot has every task, the same
// bytes as the fold; a finished file from another fold is refused and the
// lanes are read again.
func TestAnOpenOnlyReadLeavesFinishedTasksOutAndCountsThem(t *testing.T) {
	r, keys, w := snapFixture(t)
	mustAppend(t, r, w, Event{Kind: KindFile, Task: "t4", Sections: map[string]string{"spec": "s", "done-when": "- [x] it works · commit:abc1234"}}, 25)
	if err := r.MakeReady(keys, w, "t4", "", 0, 26); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(w, "t4", 300, 27, keys); err != nil {
		t.Fatal(err)
	}
	st, _, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Verify(w, "t4", st, 30, keys); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(w, "t2", "wontdo", "not now", keys, 31); err != nil {
		t.Fatal(err)
	}
	st, d, err := NewReader(r, keys).Read()
	if err != nil || st.Tasks["t4"].Done == nil || st.Tasks["t2"].Closed == nil {
		t.Fatalf("fixture: %v", err)
	}
	want := stateBytes(t, st, d)
	forgetVerified()
	open := NewReader(r, keys)
	open.OpenOnly = true
	ost, _, err := open.Read()
	if err != nil || open.CommitsRead != 0 {
		t.Fatalf("open-only read %d commits: %v", open.CommitsRead, err)
	}
	if !ost.OpenOnly || len(ost.Tasks) != 2 || ost.Tasks["t2"] != nil || ost.Tasks["t4"] != nil || ost.Finished == nil || ost.Finished.Done != 1 || ost.Finished.Closed != 1 {
		t.Fatalf("open-only state: %d tasks, finished %+v", len(ost.Tasks), ost.Finished)
	}
	full, fd, err := NewReader(r, keys).Read()
	if err != nil || full.OpenOnly || stateBytes(t, full, fd) != want {
		t.Fatalf("a full read of the snapshot differs from the fold: %v", err)
	}
	fin := r.snapshotPath() + ".finished"
	b, _ := readFile(fin)
	if err := writeFile(fin, []byte(strings.Replace(string(b), `"vector":"`, `"vector":"x`, 1))); err != nil {
		t.Fatal(err)
	}
	again := NewReader(r, keys)
	st3, _, err := again.Read()
	if err != nil || again.CommitsRead == 0 || len(st3.Tasks) != 4 {
		t.Fatalf("a mismatched finished file was trusted: read %d commits, %d tasks, %v", again.CommitsRead, len(st3.Tasks), err)
	}
}

func readFile(p string) ([]byte, error)  { return os.ReadFile(p) }
func writeFile(p string, b []byte) error { return os.WriteFile(p, b, 0o600) }

// A snapshot outlives a rebuild that leaves the fold's code alone, and no
// build whose fold differs reads it: its key hashes the Go version and every
// non-test source file of this package and of sshsig, which decides the
// signatures the fold accepts, and nothing else.
func TestTheSnapshotKeyIsTheFoldsSourceAndNothingElse(t *testing.T) {
	for dir, fsys := range map[string]fs.FS{".": source, "../sshsig": sshsig.Source} {
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for _, e := range ents {
			if n := e.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
				want = append(want, n)
			}
		}
		if got := foldSources(fsys); !slices.Equal(got, want) {
			t.Fatalf("the key hashes %v of %s, want every non-test source file %v", got, dir, want)
		}
	}
	kern := fstest.MapFS{"fold.go": {Data: []byte("package kernel // a")}, "fold_test.go": {Data: []byte("package kernel")}}
	sig := fstest.MapFS{"sshsig.go": {Data: []byte("package sshsig // a")}}
	id := foldID("go1", kern, sig)
	if foldID("go2", kern, sig) == id {
		t.Fatal("another Go version kept the key")
	}
	kern["fold_test.go"] = &fstest.MapFile{Data: []byte("package kernel // a new test")}
	if foldID("go1", kern, sig) != id {
		t.Fatal("a change to a test file changed the key")
	}
	sig["sshsig.go"] = &fstest.MapFile{Data: []byte("package sshsig // b")} // same length
	if foldID("go1", kern, sig) == id {
		t.Fatal("a change to signature checking kept the key")
	}
	sig["sshsig.go"] = &fstest.MapFile{Data: []byte("package sshsig // a")}
	kern["fold.go"] = &fstest.MapFile{Data: []byte("package kernel // b")}
	if foldID("go1", kern, sig) == id {
		t.Fatal("a change to the fold kept the key")
	}
	if FoldID != foldID(runtime.Version(), source, sshsig.Source) || FoldID == "" {
		t.Fatal("the key in use is not the fold's source")
	}
}

// A verdict file written by other checking code is ignored and rewritten:
// a fix to sshsig, or to how the kernel splits signed bytes, rechecks every
// signature the old code passed.
func TestVerdictsFromOtherCheckingCodeAreIgnoredAndRewritten(t *testing.T) {
	r, keys, _ := snapFixture(t)
	NewReader(r, keys).Read()
	path := r.verified().path
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if lines[0] != verdictHeader || len(lines) < 2 {
		t.Fatalf("verdict file does not open with this code's id: %q", lines[0])
	}
	if want := "checks " + foldID(runtime.Version(), sshsig.Source); verdictHeader != want {
		t.Fatalf("verdicts keyed by %q, not the Go version and sshsig alone", verdictHeader)
	}
	other := "checks " + strings.Repeat("0", 64)
	os.WriteFile(path, []byte(other+"\n"+strings.Join(lines[1:], "\n")+"\n"), 0o600)
	forgetVerified()
	before := SignatureChecks
	rd := NewReader(r, keys)
	rd.OpenOnly = false
	os.Remove(filepath.Join(filepath.Dir(path), "snapshot"))
	if _, _, err := rd.Read(); err != nil {
		t.Fatal(err)
	}
	if got := SignatureChecks - before; got < int64(len(lines)-1) {
		t.Fatalf("%d signatures rechecked of %d the other code passed", got, len(lines)-1)
	}
	b, _ = os.ReadFile(path)
	now := strings.Split(strings.TrimSpace(string(b)), "\n")
	if now[0] != verdictHeader || len(now) != len(lines) {
		t.Fatalf("file not rewritten under this code: first %q, %d lines of %d", now[0], len(now), len(lines))
	}
}

// A writer killed between writing its temporary file and renaming it leaves
// that file for good; the next write of the same snapshot removes it once it
// is an hour old, and leaves a live writer's file and another snapshot's alone.
func TestASnapshotWriteRemovesTempFilesAKilledWriterLeft(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "snapshot")
	old := time.Now().Add(-2 * time.Hour)
	for _, name := range []string{"snapshot.123.tmp", "snapshot.finished.456.tmp", "snapshot.789.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("torn"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"snapshot.123.tmp", "snapshot.finished.456.tmp"} {
		if err := os.Chtimes(filepath.Join(dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if !writeLines(path, map[string]int{"v": 1}, map[string]*Task{}) {
		t.Fatal("the snapshot write failed")
	}
	gone := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return os.IsNotExist(err)
	}
	if !gone("snapshot.123.tmp") {
		t.Error("a killed writer's two-hour-old temporary file is still there after the next write")
	}
	if gone("snapshot.789.tmp") {
		t.Error("a write removed a fresh temporary file, which a live writer may still be filling")
	}
	if gone("snapshot.finished.456.tmp") {
		t.Error("a write of snapshot removed snapshot.finished's temporary file")
	}
	if gone("snapshot") {
		t.Error("the snapshot itself is missing")
	}
}
