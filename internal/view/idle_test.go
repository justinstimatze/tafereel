package view

import (
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// An agent is idle while it holds no lease and a task it may take sits
// ready: time it holds a lease, time nothing it may take is ready, and time
// before since are not idle, and a task delegated to another agent does not
// count against it.
func TestIdleHoursCountTimeWithNoLeaseWhileTakeableWorkWasReady(t *testing.T) {
	const h = 3600
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"open":  {ID: "open"},
		"other": {ID: "other", Fields: map[string]string{"delegate": "b1@justin"}},
		"done":  {ID: "done"},
		"also":  {ID: "also"},
	}}
	fences := map[string]map[int]kernel.Tenure{
		"done": {1: {Holder: "a1@justin", Start: 4 * h, End: 6 * h}, 2: {Holder: "b1@justin", Start: 0, End: 1 * h}},
	}
	ready := map[string][]kernel.Span{
		"open":  {{Start: 2 * h, End: 8 * h}}, // a1 holds "done" from 4h to 6h of it
		"other": {{Start: 9 * h, End: 12 * h}},
		"also":  {{Start: 5 * h, End: 7 * h}}, // overlaps "open": the same hours count once
	}
	idle := IdleHours(st, fences, ready, 3*h, 10*h)
	if idle["a1@justin"] != 3 { // 3h-4h and 6h-8h; the 2h-3h before since and "other" (b1's) do not count
		t.Fatalf("a1 idle %v hours, want 3: %v", idle["a1@justin"], idle)
	}
	if idle["b1@justin"] != 6 { // "open" 3h-8h and "other" 9h-10h, clipped to since and now
		t.Fatalf("b1 idle %v hours, want 6: %v", idle["b1@justin"], idle)
	}
}
