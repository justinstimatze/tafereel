package kernel

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A batch writes exactly the commits that one Append at a time would, onto a
// new lane and onto one that already has events, in one pack and one ref
// update, and every event reads back with its signature checked.
func TestABatchWritesTheSameCommitsAsOneAtATime(t *testing.T) {
	s := newSigner("plan")
	var evs []Event
	for i := range 40 {
		e := Event{V: 1, Kind: KindEvidence, Task: "t1", Text: fmt.Sprintf("seen %d", i%7)}
		if i == 0 {
			e = Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}
		}
		evs = append(evs, e)
	}
	one, batch := newRepo(t), newRepo(t)
	if _, err := one.Append(s, 0, evs[0], 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := batch.Append(s, 0, evs[0], 1000); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, e := range evs[1:] {
		oid, err := one.Append(s, 0, e, 1000)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, oid)
	}
	got, err := batch.AppendBatch(s, 0, evs[1:], 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("batch commits differ from one at a time:\n%v\n%v", got, want)
	}
	if a, b := one.resolve(LaneRef("plan", 0)), batch.resolve(LaneRef("plan", 0)); a != b || a != want[len(want)-1] {
		t.Fatalf("lane tips %s and %s", a, b)
	}
	read, dropped, err := batch.ReadLanes(keysOf(s), newVerified())
	if err != nil || len(dropped) != 0 || len(read) != len(evs) {
		t.Fatalf("read back %d events, dropped %v, %v", len(read), dropped, err)
	}
	if fsck, err := batch.git("", "fsck", "--strict"); err != nil {
		t.Fatalf("fsck: %v %s", err, fsck)
	}
	fresh := newRepo(t)
	if _, err := fresh.AppendBatch(s, 0, evs, 1000); err != nil {
		t.Fatal(err)
	}
	if fresh.resolve(LaneRef("plan", 0)) != want[len(want)-1] {
		t.Fatal("a batch onto a new lane wrote different commits")
	}
}

// A batch with one invalid event writes nothing.
func TestABatchWithAnInvalidEventWritesNothing(t *testing.T) {
	r, s := newRepo(t), newSigner("plan")
	evs := []Event{{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, {V: 1, Kind: "nonsense", Task: "t1"}}
	if _, err := r.AppendBatch(s, 0, evs, 1000); err == nil {
		t.Fatal("an invalid event was accepted")
	}
	if out, _ := r.git("", "for-each-ref"); strings.TrimSpace(out) != "" {
		t.Fatalf("refs written: %s", out)
	}
}
