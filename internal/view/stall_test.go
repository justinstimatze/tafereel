package view

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// The brief names why the last holder gave unfinished work back, so the
// next one reads the cause before the note.
func TestTheBriefShowsWhyTheLastHolderLetGo(t *testing.T) {
	evs := fixture()
	evs = append(evs, ev("handoff", "carol", 170, kernel.Event{Text: "the deploy key is missing", Reason: "needs-access"}))
	txt := Brief(kernel.Fold(evs).Tasks["t1"], nil, BriefMax).Text
	if !strings.Contains(txt, "by carol, stalled: needs-access):") {
		t.Fatalf("the brief does not name the stall reason:\n%s", txt)
	}
	plain := Brief(kernel.Fold(fixture()).Tasks["t1"], nil, BriefMax).Text
	if strings.Contains(plain, "stalled") {
		t.Fatalf("a handoff without a reason shows one:\n%s", plain)
	}
}

// Stats counts stalls in its window by reason, each reaped lease as
// lease-expired, and prints them on one line.
func TestStatsCountsStallsByReason(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"a": {ID: "a", Handoffs: []kernel.Entry{
			{By: "w@justin", At: 90, Reason: "needs-person"}, // before the window
			{By: "w@justin", At: 110, Reason: "needs-person"},
			{By: "w@justin", At: 120},
		}},
		"b": {ID: "b", Handoffs: []kernel.Entry{
			{By: "v@justin", At: 130, Reason: "needs-person"},
			{By: "w@justin", At: 140, Reason: "tooling-failed"},
		}},
	}}
	fences := map[string]map[int]kernel.Tenure{
		"a": {1: {Holder: "w@justin", End: 150, EndedBy: "reap"}},
	}
	s := StatsOf(st, fences, 100, "")
	want := map[string]int{"needs-person": 2, "tooling-failed": 1, kernel.LeaseExpired: 1}
	if len(s.Stalls) != len(want) {
		t.Fatalf("stalls %v, want %v", s.Stalls, want)
	}
	for r, n := range want {
		if s.Stalls[r] != n {
			t.Fatalf("stalls %v, want %v", s.Stalls, want)
		}
	}
	if txt := s.Text(); !strings.Contains(txt, "stalls by reason: lease-expired 1, needs-person 2, tooling-failed 1") {
		t.Fatalf("text:\n%s", txt)
	}
	if mine := StatsOf(st, fences, 100, "v@justin"); mine.Stalls["needs-person"] != 1 || len(mine.Stalls) != 1 {
		t.Fatalf("one agent's stalls: %v", mine.Stalls)
	}
}
