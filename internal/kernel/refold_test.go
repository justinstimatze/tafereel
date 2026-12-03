package kernel

import (
	"bytes"
	"fmt"
	mrand "math/rand"
	"testing"
)

// history is a random set of events in a few lanes, with the lease
// history and verdicts a fold is checked against, and where each lane was
// cut to make an earlier read.
type history struct {
	lanes [][]Recorded
	fence map[string]map[int]Tenure
	done  []Lease
}

func randomHistory(rng *mrand.Rand) history {
	const nLanes, nTasks = 4, 6
	agents := []string{"ann", "bob", "cy", "ann"} // ann writes two lanes
	h := history{lanes: make([][]Recorded, nLanes), fence: map[string]map[int]Tenure{}}
	clock := make([]int64, nLanes)
	for i := range clock {
		clock[i] = 1000 + int64(rng.Intn(100)) // lane clocks skewed
	}
	byTask := map[string][]Recorded{}
	pick := func(task string, kinds ...string) string {
		var ids []string
		for _, e := range byTask[task] {
			for _, k := range kinds {
				if e.Kind == k {
					ids = append(ids, e.ID)
				}
			}
		}
		if len(ids) == 0 || rng.Intn(8) == 0 {
			return fmt.Sprintf("%040x", rng.Int63()) // names nothing
		}
		return ids[rng.Intn(len(ids))]
	}
	n := 10 + rng.Intn(50)
	for i := 0; i < n; i++ {
		l := rng.Intn(nLanes)
		task := fmt.Sprintf("t%d", rng.Intn(nTasks))
		if rng.Intn(6) == 0 { // another task's event: cross-task deps
			task = fmt.Sprintf("t%d", rng.Intn(nTasks))
		}
		clock[l] += int64(rng.Intn(3)) // same-second events too
		if rng.Intn(10) == 0 {
			clock[l] -= int64(rng.Intn(30)) // a clock that steps back
		}
		e := Recorded{ID: fmt.Sprintf("%040x", rng.Int63()), Agent: agents[l], At: clock[l]}
		if k := len(h.lanes[l]); k > 0 {
			e.Parent = h.lanes[l][k-1].ID
		}
		e.Task, e.V = task, 1
		switch r := rng.Intn(14); {
		case r < 3:
			e.Kind = KindFile
			e.Objective = "plain"
			if task == "t5" {
				e.Objective = "capped"
			}
			e.Sections = map[string]string{"spec": "title " + task + "\nbody", "done-when": "- [x] it works · path:a@b"}
			if rng.Intn(3) == 0 {
				e.Key = fmt.Sprintf("K-%d", 1+rng.Intn(12))
			}
		case r < 6:
			e.Kind, e.Section, e.Text = KindPatch, []string{"spec", "done-when", "notes"}[rng.Intn(3)], fmt.Sprintf("v%d", i)
			if e.Section == "done-when" {
				e.Text = "- [x] changed " + e.Text
			}
			if rng.Intn(5) > 0 {
				e.Base = pick(task, KindFile, KindPatch)
			}
		case r < 7:
			e.Kind, e.Text, e.Ref = KindEvidence, fmt.Sprintf("ran %d", i), "commit:abc"
		case r < 8:
			e.Kind, e.Text = KindHandoff, fmt.Sprintf("left %d", i)
		case r < 9:
			e.Kind, e.Text = KindComment, fmt.Sprintf("said %d", i)
			if rng.Intn(2) == 0 {
				e.ReplyTo = pick(task, KindComment)
			}
		case r < 10:
			e.Kind, e.Redacts = KindRedact, pick(task, KindPatch, KindEvidence, KindComment, KindFile)
		case r < 11:
			e.Kind, e.Section, e.Winner = KindResolve, "spec", pick(task, KindPatch, KindFile)
		case r < 12:
			e.Kind, e.Text, e.Outcome = KindClose, "dropped", "wontdo"
		case r < 13:
			e.Kind = KindFields
			e.Set = map[string]string{"priority": fmt.Sprint(rng.Intn(4))}
			if rng.Intn(3) == 0 {
				e.Key = fmt.Sprintf("K-%d", 1+rng.Intn(12))
			}
		default:
			e.Kind, e.Text, e.Of = KindReopen, "failed again", "bob"
		}
		if rng.Intn(5) == 0 {
			e.Fence = 1 + rng.Intn(2)
		}
		h.lanes[l] = append(h.lanes[l], e)
		byTask[task] = append(byTask[task], e)
	}
	for i := 0; i < nTasks; i++ {
		task := fmt.Sprintf("t%d", i)
		if rng.Intn(2) == 0 {
			h.fence[task] = map[int]Tenure{1: {Holder: agents[rng.Intn(nLanes)], Start: 1000, End: 1000 + int64(rng.Intn(120))}}
		}
		if rng.Intn(2) == 0 {
			h.done = append(h.done, Lease{OID: fmt.Sprintf("%040x", rng.Int63()), Task: task, Holder: "bob",
				At: 1000 + int64(rng.Intn(150)), Checked: pick(task, KindFile, KindPatch)})
		}
	}
	return h
}

// laneParents is each event of the touched tasks with Parent set to the
// nearest earlier event of its own task in its lane: what a reader that
// keeps only a task's events can know.
func laneParents(lanes [][]Recorded, touched map[string]bool) []Recorded {
	var out []Recorded
	for _, lane := range lanes {
		last := map[string]string{}
		for _, e := range lane {
			if !touched[e.Task] {
				continue
			}
			e.Parent = last[e.Task]
			last[e.Task] = e.ID
			out = append(out, e)
		}
	}
	return out
}

// Folding the tasks a change touched again, alone, against the state
// before the change gives the bytes a full fold of everything gives: under
// skewed and stepped-back clocks, lanes that chain across tasks, late
// filings, redactions, contests, fences, verdicts, closes, reopens and
// short names, and the same with finished tasks held slim. Where it cannot
// know (a budget or a shared short name), it says so instead of guessing.
func TestATaskFoldedAgainAloneMatchesTheWholeFold(t *testing.T) {
	rng := mrand.New(mrand.NewSource(7))
	const trials = 2000
	folded, fallbacks := 0, 0
	for trial := 0; trial < trials; trial++ {
		h := randomHistory(rng)
		objs := map[string]Objective{"plain": {}, "capped": {}}
		if trial%4 == 0 {
			objs["capped"] = Objective{Budget: 2}
		}
		var all, before []Recorded
		touched := map[string]bool{}
		for _, lane := range h.lanes {
			cut := rng.Intn(len(lane) + 1)
			all = append(all, lane...)
			before = append(before, lane[:cut]...)
			for _, e := range lane[cut:] {
				touched[e.Task] = true
			}
		}
		// The lease history and verdicts move too: a task whose fences
		// or verdict changed is touched.
		fence1 := map[string]map[int]Tenure{}
		for task, f := range h.fence {
			if rng.Intn(3) == 0 {
				touched[task] = true
				continue
			}
			fence1[task] = f
		}
		var done1 []Lease
		for _, d := range h.done {
			if rng.Intn(3) == 0 {
				touched[d.Task] = true
				continue
			}
			done1 = append(done1, d)
		}
		o1 := Opts{Fences: fence1, Done: done1, Objectives: objs}
		o2 := Opts{Fences: h.fence, Done: h.done, Objectives: objs}
		want := FoldWith(all, o2)
		prev := FoldWith(before, o1)
		evs := laneParents(h.lanes, touched)
		got, ok := Refold(prev, touched, evs, o2)
		if !ok {
			fallbacks++
			continue
		}
		folded++
		if g, w := got.JSON(), want.JSON(); !bytes.Equal(g, w) {
			t.Fatalf("trial %d, touched %v: refold differs\n got %s\nwant %s", trial, touched, g, w)
		}
		slim, ok := Refold(prev.Slimmed(), touched, evs, o2)
		if !ok {
			t.Fatalf("trial %d: a slim state fell back where a whole one did not", trial)
		}
		if g, w := slim.Slimmed().JSON(), want.Slimmed().JSON(); !bytes.Equal(g, w) {
			t.Fatalf("trial %d, touched %v: slim refold differs\n got %s\nwant %s", trial, touched, g, w)
		}
	}
	if folded < trials/2 {
		t.Fatalf("only %d of %d trials refolded (%d fell back): the test is not exercising Refold", folded, trials, fallbacks)
	}
	t.Logf("%d refolded, %d fell back", folded, fallbacks)
}

// A task that lost a short name to a touched task may win it now, as when
// the touched task's naming is fenced out: who holds the name then turns
// on the order across tasks, so Refold leaves it to a full fold.
func TestARefoldGivesUpWhenAnotherTaskLostItsShortNameToATouchedOne(t *testing.T) {
	id := func(n int) string { return fmt.Sprintf("%040x", n) }
	evs := []Recorded{
		{ID: id(1), Agent: "ann", At: 100, Event: Event{V: 1, Kind: KindFile, Task: "x", Sections: map[string]string{"spec": "x"}}},
		{ID: id(2), Parent: id(1), Agent: "ann", At: 101, Event: Event{V: 1, Kind: KindFields, Task: "x", Key: "K-1", Fence: 1,
			Set: map[string]string{"priority": "1"}}},
		{ID: id(3), Agent: "bob", At: 105, Event: Event{V: 1, Kind: KindFile, Task: "u", Key: "K-1", Sections: map[string]string{"spec": "u"}}},
	}
	o1 := Opts{Fences: map[string]map[int]Tenure{"x": {1: {Holder: "ann", Start: 90}}}}
	o2 := Opts{Fences: map[string]map[int]Tenure{"x": {1: {Holder: "ann", Start: 90, End: 100}}}} // the naming is now fenced
	prev := FoldWith(evs, o1)
	if prev.Keys["K-1"] != "x" {
		t.Fatalf("before: K-1 names %q, want x", prev.Keys["K-1"])
	}
	if want := FoldWith(evs, o2); want.Keys["K-1"] != "u" {
		t.Fatalf("a full fold gives K-1 to %q, want u", want.Keys["K-1"])
	}
	x := laneParents([][]Recorded{evs[:2]}, map[string]bool{"x": true})
	if _, ok := Refold(prev, map[string]bool{"x": true}, x, o2); ok {
		t.Fatal("Refold folded x alone though u lost K-1 to it")
	}
}

// Two filings an agent writes in the same second that name the same short
// name give it to the one written first, every trial, whatever their oids
// sort to: across tasks, the fold keeps a lane's order.
func TestFilingsInOneSecondNameKeysInTheOrderWritten(t *testing.T) {
	for trial := 0; trial < 20; trial++ {
		r := newRepo(t)
		a := newSigner("ann")
		mustAppend(t, r, a, Event{Kind: KindFile, Task: "first", Key: "K-1", Sections: map[string]string{"spec": "x"}}, 100)
		mustAppend(t, r, a, Event{Kind: KindFile, Task: fmt.Sprintf("second%d", trial), Key: "K-1", Sections: map[string]string{"spec": "y"}}, 100)
		evs, _ := read(t, r, keysOf(a))
		if got := Fold(evs).Keys["K-1"]; got != "first" {
			t.Fatalf("trial %d: K-1 names %q, want the first filing", trial, got)
		}
	}
}

// A touched task that newly names a short name another task holds may win
// it, when its naming comes first in the fold's order: Refold leaves that
// to a full fold.
func TestARefoldGivesUpWhenATouchedTaskNamesAnotherTasksShortName(t *testing.T) {
	id := func(n int) string { return fmt.Sprintf("%040x", n) }
	xFile := Recorded{ID: id(1), Agent: "ann", At: 50, Event: Event{V: 1, Kind: KindFile, Task: "x", Sections: map[string]string{"spec": "x"}}}
	uFile := Recorded{ID: id(2), Agent: "bob", At: 200, Event: Event{V: 1, Kind: KindFile, Task: "u", Key: "K-1", Sections: map[string]string{"spec": "u"}}}
	xName := Recorded{ID: id(3), Parent: id(1), Agent: "ann", At: 100, Event: Event{V: 1, Kind: KindFields, Task: "x", Key: "K-1",
		Set: map[string]string{"priority": "1"}}}
	prev := FoldWith([]Recorded{xFile, uFile}, Opts{})
	if want := FoldWith([]Recorded{xFile, uFile, xName}, Opts{}); want.Keys["K-1"] != "x" {
		t.Fatalf("a full fold gives K-1 to %q, want x", want.Keys["K-1"])
	}
	if _, ok := Refold(prev, map[string]bool{"x": true}, []Recorded{xFile, xName}, Opts{}); ok {
		t.Fatal("Refold folded x alone though u held the name x now takes")
	}
}
