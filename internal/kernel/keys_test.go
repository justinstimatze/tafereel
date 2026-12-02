package kernel

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

// Filers racing for the next short name each get a different one, and
// together they take every number from 1 up with none skipped.
func TestTwoFilersNeverGetTheSameShortName(t *testing.T) {
	r := newRepo(t)
	const n = 8
	got := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k, err := r.TakeKey("ACME", fmt.Sprintf("t%d", i))
			if err != nil {
				t.Error(err)
			}
			got[i] = k
		}()
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, k := range got {
		if seen[k] {
			t.Fatalf("%s handed out twice: %v", k, got)
		}
		seen[k] = true
	}
	for i := 1; i <= n; i++ {
		if !seen[fmt.Sprintf("ACME-%d", i)] {
			t.Fatalf("ACME-%d never handed out: %v", i, got)
		}
	}
}

// A short name finds the task it was reserved for without folding, and one
// never reserved finds nothing.
func TestAShortNameFindsItsTask(t *testing.T) {
	r := newRepo(t)
	if err := r.ReserveKeys(map[string]string{"ACME-4131": "lin-abc"}); err != nil {
		t.Fatal(err)
	}
	if got := r.KeyTask("ACME-4131"); got != "lin-abc" {
		t.Fatalf("ACME-4131 finds %q", got)
	}
	if got := r.KeyTask("ACME-9"); got != "" {
		t.Fatalf("an unreserved name finds %q", got)
	}
	if k, err := r.TakeKey("ACME", "t2"); err != nil || k != "ACME-4132" {
		t.Fatalf("next name after an import is %q %v, want ACME-4132", k, err)
	}
}

// Reserving a name again for the same task is a no-op, so an interrupted
// import can rerun; reserving it for another task refuses the whole set.
func TestAReservedNameIsNeverMovedToAnotherTask(t *testing.T) {
	r := newRepo(t)
	if err := r.ReserveKeys(map[string]string{"ACME-1": "a"}); err != nil {
		t.Fatal(err)
	}
	if err := r.ReserveKeys(map[string]string{"ACME-1": "a", "ACME-2": "b"}); err != nil {
		t.Fatalf("rerun refused: %v", err)
	}
	if err := r.ReserveKeys(map[string]string{"ACME-1": "c", "ACME-3": "d"}); err == nil {
		t.Fatal("a held name was moved to another task")
	}
	if r.KeyTask("ACME-1") != "a" || r.KeyTask("ACME-3") != "" {
		t.Fatalf("a refused set wrote something: ACME-1=%q ACME-3=%q", r.KeyTask("ACME-1"), r.KeyTask("ACME-3"))
	}
}

// Two filings naming the same key (only a hand-written event can) leave the
// name on one task, the same one whatever order the fold reads them in, and
// the other filing is still filed, without it.
func TestTheFoldGivesAShortNameToOneTask(t *testing.T) {
	r := newRepo(t)
	a, b := newSigner("a"), newSigner("b")
	for _, w := range []struct {
		s    Signer
		task string
	}{{a, "t1"}, {b, "t2"}} {
		if _, err := r.Append(w.s, 0, Event{V: 1, Kind: KindFile, Task: w.task, Key: "ACME-7", Sections: map[string]string{"spec": "x"}}, 100); err != nil {
			t.Fatal(err)
		}
	}
	st, _, err := NewReader(r, keysOf(a, b)).Read()
	if err != nil {
		t.Fatal(err)
	}
	owner := st.Keys["ACME-7"]
	other := map[string]string{"t1": "t2", "t2": "t1"}[owner]
	if owner == "" || st.Tasks[owner].Key != "ACME-7" || st.Tasks[other] == nil || st.Tasks[other].Key != "" {
		t.Fatalf("keys %v, t1 %+v, t2 %+v", st.Keys, st.Tasks["t1"], st.Tasks["t2"])
	}
	if err := (Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Key: "ACME-8"}).Validate(); err == nil {
		t.Fatal("a patch carried a key")
	}
}

// A task filed without a name takes one later on a fields event, as one
// filed in tafereel does once its Linear issue exists. It keeps its first:
// a second name, or a name another task holds, changes nothing.
func TestATaskFiledWithoutANameTakesOneOnce(t *testing.T) {
	r := newRepo(t)
	a := newSigner("a")
	write := func(e Event) {
		t.Helper()
		if _, err := r.Append(a, 0, e, 100); err != nil {
			t.Fatal(err)
		}
	}
	write(Event{V: 1, Kind: KindFile, Task: "named", Key: "ACME-1", Sections: map[string]string{"spec": "x"}})
	write(Event{V: 1, Kind: KindFile, Task: "native", Sections: map[string]string{"spec": "y"}})
	write(Event{V: 1, Kind: KindFields, Task: "native", Key: "ACME-1"})
	write(Event{V: 1, Kind: KindFields, Task: "native", Key: "ACME-2"})
	write(Event{V: 1, Kind: KindFields, Task: "native", Key: "ACME-3"})
	write(Event{V: 1, Kind: KindFields, Task: "named", Key: "ACME-4"})
	st, _, err := NewReader(r, keysOf(a)).Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks["native"].Key != "ACME-2" || st.Tasks["named"].Key != "ACME-1" || st.Keys["ACME-3"] != "" || st.Keys["ACME-4"] != "" {
		t.Fatalf("native %q, named %q, keys %v", st.Tasks["native"].Key, st.Tasks["named"].Key, st.Keys)
	}
}

// Names reserved by the thousand, as an import does, are packed into one
// file, so the hook's ref listing on every prompt does not open each one.
func TestManyReservedNamesArePackedSoTheHookStaysFast(t *testing.T) {
	r := newRepo(t)
	keys := map[string]string{}
	for i := 0; i < packKeysAt; i++ {
		keys[fmt.Sprintf("ENG-%d", i+1)] = fmt.Sprintf("t%d", i+1)
	}
	if err := r.ReserveKeys(keys); err != nil {
		t.Fatal(err)
	}
	loose, _ := filepath.Glob(filepath.Join(r.Dir, KeyPrefix, "*"))
	if len(loose) != 0 {
		t.Fatalf("%d names left as loose refs", len(loose))
	}
	if got := r.KeyTask("ENG-7"); got != "t7" {
		t.Fatalf("ENG-7 names %q after packing", got)
	}
}
