package view

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// One verifier passed twelve tasks in the window and two others one each.
// A three-task draw takes one task from each verifier under every seed, so
// a verifier that passed few tasks is still checked; a draw larger than the
// verifiers fills from the busy one, and the same seed draws the same
// sample every time.
func TestAuditDrawReachesEveryVerifierBeforeAnyTwice(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{}}
	for i := range 14 {
		by := "busy"
		switch i {
		case 12:
			by = "quiet"
		case 13:
			by = "new"
		}
		id := fmt.Sprintf("t%02d", i)
		st.Tasks[id] = &kernel.Task{ID: id, Done: &kernel.Verdict{By: by, At: 100}}
	}
	firsts := map[string]bool{}
	for s := range 50 {
		seed := fmt.Sprint("seed", s)
		got := AuditSample(st, nil, 0, 1000, 3, seed, "auditor")
		if again := AuditSample(st, nil, 0, 1000, 3, seed, "auditor"); !slices.Equal(got, again) {
			t.Fatalf("seed %s drew %v then %v", seed, got, again)
		}
		by := map[string]bool{}
		for _, id := range got {
			by[st.Tasks[id].Done.By] = true
		}
		if len(got) != 3 || len(by) != 3 {
			t.Fatalf("seed %s drew %v, not one task from each of three verifiers", seed, got)
		}
		firsts[got[0]] = true
	}
	if len(firsts) < 2 {
		t.Fatal("fifty seeds never changed the first task drawn; the draw does not depend on the seed")
	}
	all := AuditSample(st, nil, 0, 1000, 20, "s", "auditor")
	if len(all) != 14 {
		t.Fatalf("a draw larger than the pool: %d of 14", len(all))
	}
}

// Past five cited commits the record line names the newest five and counts
// the rest, so a long-lived task's line stays one line.
func TestTheRecordLineNamesTheNewestFiveCommitsAndCountsTheOlder(t *testing.T) {
	tk := &kernel.Task{ID: "t1"}
	for i := range 7 {
		tk.Evidence = append(tk.Evidence, kernel.Entry{Ref: fmt.Sprintf("commit:%d0000000000000000", i)})
	}
	b, ok := recordBlock(tk)
	want := "commits cited, newest first: 600000000000, 500000000000, 400000000000, 300000000000, 200000000000 and 2 older"
	if !ok || !strings.Contains(b.head, want) {
		t.Fatalf("record line: %q", b.head)
	}
}

// An auditor never draws a task it once held, even one someone else
// verified: its second check would not be independent of its own work.
func TestAuditNeverDrawsATaskTheAuditorHeld(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"t1": {ID: "t1", Done: &kernel.Verdict{By: "v", At: 100}},
		"t2": {ID: "t2", Done: &kernel.Verdict{By: "v", At: 100}},
	}}
	fences := map[string]map[int]kernel.Tenure{"t1": {1: {Holder: "auditor", Start: 10, End: 20}}}
	if got := AuditSample(st, fences, 0, 1000, 5, "s", "auditor"); !slices.Equal(got, []string{"t2"}) {
		t.Fatalf("drew %v, want only t2", got)
	}
}
