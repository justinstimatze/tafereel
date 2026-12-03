package kernel

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

// The reader caches every event it read, and each keeps its parent id. That
// id must be its own copy: a substring of the commit header would keep the
// whole header, signature and all, alive for as long as the event is cached.
func TestAnEventsParentIdDoesNotKeepItsCommitAlive(t *testing.T) {
	sig := strings.Repeat(" "+strings.Repeat("A", 70)+"\n", 120) // ~8 KB, as an armored signature runs
	const n = 500
	parents := make([]string, 0, n)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range n {
		raw := fmt.Sprintf("tree %040d\nparent %040d\nauthor w1 <w1> 1 +0000\ncommitter w1 <w1> 1 +0000\ngpgsig -----BEGIN SSH SIGNATURE-----\n%s -----END SSH SIGNATURE-----\n\nevent\n", i, i, sig)
		_, _, _, p := sshsig.SplitCommit([]byte(raw))
		parents = append(parents, p)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	if kept := int64(after.HeapAlloc) - int64(before.HeapAlloc); kept > n*1024 {
		t.Fatalf("%d parent ids keep %d KB alive, about the size of their commits", n, kept>>10)
	}
	if parents[7] != fmt.Sprintf("%040d", 7) {
		t.Fatalf("parent id: %q", parents[7])
	}
}

// A snapshot is written as its header and then one line per task, so
// neither saving nor loading one needs the whole file in memory at once.
func TestASnapshotIsWrittenAsAHeaderThenOneLinePerTask(t *testing.T) {
	r, keys, _ := snapFixture(t)
	st, _, err := NewReader(r, keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	b, err := readFile(r.snapshotPath())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) != 1+len(st.Tasks) {
		t.Fatalf("snapshot has %d lines for %d tasks:\n%s", len(lines), len(st.Tasks), b)
	}
	for _, l := range lines[1:] {
		var tl taskLine
		if err := json.Unmarshal([]byte(l), &tl); err != nil || tl.Task == nil || st.Tasks[tl.ID] == nil {
			t.Fatalf("not a task line: %s (%v)", l, err)
		}
	}
}

// A lane longer than the reader's chunk is still read whole, in order.
func TestALaneLongerThanAChunkIsReadWhole(t *testing.T) {
	defer func(n int) { readChunk = n }(readChunk)
	readChunk = 2
	r := newRepo(t)
	planner := newSigner("planner")
	keys := keysOf(planner)
	for i := range 5 {
		mustAppend(t, r, planner, Event{Kind: KindFile, Task: fmt.Sprintf("t%d", i), Sections: map[string]string{"spec": "s"}}, int64(10+i))
	}
	rd := NewReader(r, keys)
	st, _, err := rd.Read()
	if err != nil || len(st.Tasks) != 5 || rd.CommitsRead != 5 {
		t.Fatalf("read %d commits, %d tasks: %v", rd.CommitsRead, len(st.Tasks), err)
	}
}

// A reader served from the snapshot reads no lane, so it never loads the
// verdict record; the first signature looked up loads it.
func TestTheVerdictRecordLoadsOnlyWhenASignatureIsLookedUp(t *testing.T) {
	r, keys, w := snapFixture(t)
	if _, _, err := NewReader(r, keys).Read(); err != nil {
		t.Fatal(err)
	}
	forgetVerified()
	if _, _, err := NewReader(r, keys).Read(); err != nil {
		t.Fatal(err)
	}
	v := r.verified()
	if v.loaded || len(v.ok) != 0 {
		t.Fatalf("a snapshot read loaded %d verdicts", len(v.ok))
	}
	mustAppend(t, r, w, Event{Kind: KindEvidence, Task: "t1", Text: "again"}, 30)
	if _, _, err := NewReader(r, keys).Read(); err != nil {
		t.Fatal(err)
	}
	if !v.loaded || len(v.ok) == 0 {
		t.Fatal("reading lanes did not load the verdict record")
	}
}

// gcWatch is an Auth that notes the collector's target each time a read
// asks it for a key or a role, so a test sees the target the fold ran at.
type gcWatch struct {
	Keys
	seen map[int]bool
}

func (g gcWatch) note() {
	p := debug.SetGCPercent(-1)
	debug.SetGCPercent(p)
	g.seen[p] = true
}

func (g gcWatch) Key(agent string) (ed25519.PublicKey, bool) { g.note(); return g.Keys.Key(agent) }
func (g gcWatch) Can(agent, role string, at int64) bool      { g.note(); return g.Keys.Can(agent, role, at) }

// A full fold allocates several times what it keeps, and at the default
// target the heap grows to twice the live data before a collection: the
// peak of a cold start. It runs the collector tight, gives the process its
// own target back after, and leaves an operator's GOGC alone.
func TestAFullFoldRunsTheCollectorTightUnlessGOGCIsSet(t *testing.T) {
	r := newRepo(t)
	a := newSigner("alice")
	mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] x"}}, 100)
	mustAppend(t, r, a, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "s2"}, 110)
	defer debug.SetGCPercent(debug.SetGCPercent(77))

	t.Setenv("GOGC", "")
	w := gcWatch{keysOf(a), map[int]bool{}}
	if _, _, err := NewReader(r, w).Read(); err != nil {
		t.Fatal(err)
	}
	if len(w.seen) != 1 || !w.seen[foldGCPercent] {
		t.Fatalf("the read ran at targets %v, want only %d", w.seen, foldGCPercent)
	}
	if p := debug.SetGCPercent(77); p != 77 {
		t.Fatalf("after the read the target is %d, want the process's own 77 back", p)
	}

	t.Setenv("GOGC", "77")
	w = gcWatch{keysOf(a), map[int]bool{}}
	if _, _, err := NewReader(r, w).Read(); err != nil {
		t.Fatal(err)
	}
	if len(w.seen) != 1 || !w.seen[77] {
		t.Fatalf("with GOGC set the read ran at targets %v, want only the operator's 77", w.seen)
	}
}
