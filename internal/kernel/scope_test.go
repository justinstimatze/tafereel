package kernel

import (
	"strings"
	"testing"
)

// A planner limited to objectives cannot move a task out of them, to
// another objective or to none, nor into them from outside.
func TestAScopedPlannerCannotRetargetATaskAcrossItsObjectives(t *testing.T) {
	p := &Policy{Doc: PolicyDoc{Agents: map[string]Delegation{"p@justin": {Roles: []string{RolePlanner}, Objectives: []string{"pai"}}}}}
	mine, theirs := &Task{ID: "t1", Objective: "pai"}, &Task{ID: "t2", Objective: "lexicon"}
	for _, c := range []struct {
		t    *Task
		to   string
		want string
	}{
		{mine, "", "touches no objective"},
		{mine, "lexicon", "touches lexicon"},
		{theirs, "pai", "touches lexicon"},
		{mine, "pai", ""},
	} {
		got := OutOfScope(p, "p@justin", c.t, Event{Kind: KindRetarget, Task: c.t.ID, Objective: c.to})
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Fatalf("retarget %s from %q to %q: %q, want %q", c.t.ID, c.t.Objective, c.to, got, c.want)
		}
	}
}
