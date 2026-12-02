package kernel

import (
	"strings"
	"testing"
)

func statusEv(id string, at int64, name string) Recorded {
	return Recorded{Event: Event{V: 1, Kind: KindStatus, Task: "t1", Status: name}, ID: id, Agent: "w", At: at}
}

// A task's status is the last status written, spelled as the workflow
// spells it. A done or closed name on a task that has not ended does not
// show: the lifecycle comes from verify and close, never from a label.
func TestTheLastStatusWrittenStands(t *testing.T) {
	st := Fold([]Recorded{filed(), statusEv("a", 2, "in progress"), statusEv("b", 3, "Shipped"), statusEv("c", 4, "in review")})
	if got := st.Tasks["t1"]; got.Status != "In Review" || got.StatusAt != 4 || got.StatusBy != "w" {
		t.Fatalf("status %q at %d by %q, want In Review at 4 by w", got.Status, got.StatusAt, got.StatusBy)
	}
	st = Fold([]Recorded{filed(), statusEv("a", 2, "In Progress"), statusEv("b", 3, "Done")})
	if got := StatusName(DefaultStatuses, st.Tasks["t1"], false); got != "Backlog" {
		t.Fatalf("a task labelled Done but not done shows %q", got)
	}
}

// The name a task shows follows its lifecycle: the close outcome's status
// once closed (done elsewhere, with no status of its own, reads as Done), the Done status once done, else the last name set, else the
// workflow's first name for where it stands.
func TestAStatusNameFollowsTheLifecycle(t *testing.T) {
	d := DefaultStatuses
	cases := []struct {
		name    string
		t       Task
		claimed bool
		want    string
	}{
		{"filed", Task{}, false, "Backlog"},
		{"claimed", Task{}, true, "In Progress"},
		{"named", Task{Status: "In Review"}, true, "In Review"},
		{"done", Task{Status: "In Review", Done: &Verdict{}}, false, "Done"},
		{"duplicate", Task{Closed: &Entry{}, ClosedAs: "duplicate"}, false, "Duplicate"},
		{"other close", Task{Closed: &Entry{}, ClosedAs: "obsolete"}, false, "Canceled"},
		// Done somewhere else reads as Done unless a closed status records it.
		{"done elsewhere", Task{Closed: &Entry{}, ClosedAs: "done-elsewhere"}, false, "Done"},
	}
	for _, c := range cases {
		if got := StatusName(d, &c.t, c.claimed); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A workflow in policy is checked whole: names unique and on one line,
// stages known, a closed status recording an outcome and only it, and at
// least one open and one done status.
func TestAWorkflowWithABadStatusIsRefused(t *testing.T) {
	ok := []StatusDef{{Name: "Todo", Stage: StageOpen}, {Name: "Verify", Stage: StageActive}, {Name: "Done", Stage: StageDone}}
	if err := validateStatuses(ok); err != nil {
		t.Fatal(err)
	}
	if err := validateStatuses(nil); err != nil {
		t.Fatalf("no workflow (the default) refused: %v", err)
	}
	bad := map[string][]StatusDef{
		"twice":          append(append([]StatusDef{}, ok...), StatusDef{Name: "todo", Stage: StageOpen}),
		"stage":          append(append([]StatusDef{}, ok...), StatusDef{Name: "Later", Stage: "someday"}),
		"no outcome":     append(append([]StatusDef{}, ok...), StatusDef{Name: "Canceled", Stage: StageClosed}),
		"stray outcome":  append(append([]StatusDef{}, ok...), StatusDef{Name: "Parked", Stage: StageOpen, Outcome: "wontdo"}),
		"comma":          append(append([]StatusDef{}, ok...), StatusDef{Name: "A,B", Stage: StageOpen}),
		"empty":          append(append([]StatusDef{}, ok...), StatusDef{Name: "", Stage: StageOpen}),
		"too long":       append(append([]StatusDef{}, ok...), StatusDef{Name: strings.Repeat("x", 33), Stage: StageOpen}),
		"no done status": ok[:2],
		"no open status": ok[1:],
	}
	for name, defs := range bad {
		if err := validateStatuses(defs); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := (Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Status: "Todo"}).Validate(); err == nil {
		t.Error("a patch naming a status was accepted")
	}
	if err := (Event{V: 1, Kind: KindStatus, Task: "t1", Status: " Todo"}).Validate(); err == nil {
		t.Error("a padded status name was accepted")
	}
}

// A workspace's own workflow replaces the default, read from its policy.
func TestAWorkspaceNamesItsOwnWorkflow(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w1@justin": {RoleWorker}})
	doc := f.policy(t).Doc
	doc.Statuses = []StatusDef{{Name: "Todo", Stage: StageOpen}, {Name: "Verify", Stage: StageActive}, {Name: "Done", Stage: StageDone}}
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	p := f.policy(t)
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, f.r, f.agents["w1@justin"], Event{Kind: KindStatus, Task: "t1", Status: "In Review"}, 101)
	mustAppend(t, f.r, f.agents["w1@justin"], Event{Kind: KindStatus, Task: "t1", Status: "verify"}, 102)
	st := stateOf(t, f.r, p)
	if got := st.Tasks["t1"].Status; got != "Verify" {
		t.Fatalf("status %q under the workspace's workflow, want Verify; orphans %v", got, st.Orphans)
	}
	if got := StatusName(StatusesOf(p), st.Tasks["t1"], false); got != "Verify" {
		t.Fatalf("shows %q", got)
	}
}

// machine is a small SDLC: Todo → In Progress → Verify → Done, Todo can be
// canceled, and only a verifier takes Verify to Done.
var machine = []StatusDef{
	{Name: "Todo", Stage: StageOpen, On: map[string]Transition{
		"CLAIM":  {Target: "In Progress"},
		"CANCEL": {Target: "Canceled", Owner: "person", Trigger: "a reason"},
	}},
	{Name: "In Progress", Stage: StageActive, On: map[string]Transition{"HANDOFF": {Target: "Verify", SLAHours: 24}}},
	{Name: "Verify", Stage: StageActive, On: map[string]Transition{
		"CLOSE":  {Target: "Done", Roles: []string{RoleVerifier}},
		"REOPEN": {Target: "In Progress"},
	}},
	{Name: "Done", Stage: StageDone},
	{Name: "Canceled", Stage: StageClosed, Outcome: "wontdo"},
}

func machineFleet(t *testing.T) (*fleet, *Policy) {
	t.Helper()
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w1@justin": {RoleWorker}, "v1@justin": {RoleVerifier}})
	doc := f.policy(t).Doc
	doc.Statuses = machine
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindFile, Task: "t1",
		Sections: map[string]string{"spec": "s", "done-when": "- [x] shipped · pr:1"}}, 100)
	return f, f.policy(t)
}

// Loading or changing a workflow never rewrites moves made before it: a
// skipped step written while the workflow had no exits still stands.
func TestChangingTheWorkflowNeverRewritesPastMoves(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}, "w1@justin": {RoleWorker}})
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, f.r, f.agents["w1@justin"], Event{Kind: KindStatus, Task: "t1", Status: "Verify"}, 101)
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindFile, Task: "t2", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, f.r, f.agents["w1@justin"], Event{Kind: KindStatus, Task: "t2", Status: "Verify"}, 101)
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindClose, Task: "t2", Outcome: "wontdo", Text: "dropped"}, 102)
	doc := f.policy(t).Doc
	doc.Statuses = machine
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 103); err != nil {
		t.Fatal(err)
	}
	st := stateOf(t, f.r, f.policy(t))
	if got := st.Tasks["t1"].Status; got != "Verify" || st.Tasks["t2"].Closed == nil || len(st.Orphans) != 0 {
		t.Fatalf("status %q after loading the machine, orphans %v", got, st.Orphans)
	}
}

// Done and a named close are moves too, checked when written: Done only
// along an exit whose roles the marker holds, a close only from a status
// with an exit to the status recording its outcome. Housekeeping closes no
// status names pass, and a Done recorded before a machine keeps counting.
func TestDoneAndCloseFollowTheMachine(t *testing.T) {
	f, p := machineFleet(t)
	w, v := f.agents["w1@justin"], f.agents["v1@justin"]
	read := func() *State { return stateOf(t, f.r, p) }
	if err := f.r.Verify(v, "t1", read(), 101, p); err == nil || !strings.Contains(err.Error(), "no move from Todo") {
		t.Fatalf("Done straight from Todo: %v", err)
	}
	mustAppend(t, f.r, w, Event{Kind: KindStatus, Task: "t1", Status: "In Progress"}, 102)
	mustAppend(t, f.r, w, Event{Kind: KindStatus, Task: "t1", Status: "Verify"}, 103)
	if err := f.r.Verify(w, "t1", read(), 104, p); err == nil || !strings.Contains(err.Error(), "CLOSE needs one of verifier") {
		t.Fatalf("a worker took Verify to Done: %v", err)
	}
	if err := f.r.Close(f.agents["plan@justin"], "t1", "wontdo", "not now", p, 105); err == nil || !strings.Contains(err.Error(), "no move from Verify") {
		t.Fatalf("canceled from Verify: %v", err)
	}
	if err := f.r.Verify(v, "t1", read(), 106, p); err != nil {
		t.Fatal(err)
	}
	if st := read(); st.Tasks["t1"].Done == nil {
		t.Fatalf("not done: %s", st.Tasks["t1"].NotDone)
	}
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindFile, Task: "t2", Sections: map[string]string{"spec": "s"}}, 107)
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindClose, Task: "t2", Outcome: "obsolete", Text: "gone"}, 108)
	if st := read(); st.Tasks["t2"].Closed == nil {
		t.Fatalf("a housekeeping close was refused: %v", st.Orphans)
	}
	// From In Progress a cancel is refused (no exit to Canceled), while a
	// duplicate close, an outcome no status records, goes through.
	for _, id := range []string{"t4", "t5"} {
		mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindFile, Task: id, Sections: map[string]string{"spec": "s"}}, 107)
		mustAppend(t, f.r, w, Event{Kind: KindStatus, Task: id, Status: "In Progress"}, 108)
	}
	if err := f.r.Close(f.agents["plan@justin"], "t4", "wontdo", "no", p, 109); err == nil {
		t.Fatal("canceled from In Progress")
	}
	if err := f.r.Close(f.agents["plan@justin"], "t5", "duplicate", "same as t1", p, 109); err != nil {
		t.Fatal(err)
	}
	if st := read(); st.Tasks["t4"].Closed != nil || st.Tasks["t5"].Closed == nil {
		t.Fatalf("t4 closed %v (want refused), t5 closed %v (want closed)", st.Tasks["t4"].Closed, st.Tasks["t5"].Closed)
	}
	// A Done recorded before the machine keeps counting after it loads.
	mustAppend(t, f.r, f.agents["plan@justin"], Event{Kind: KindFile, Task: "t3", Sections: map[string]string{"spec": "s", "done-when": "- [x] a · pr:2"}}, 109)
	doc := p.Doc
	doc.Statuses = nil
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 110); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Verify(v, "t3", stateOf(t, f.r, f.policy(t)), 111, f.policy(t)); err != nil {
		t.Fatal(err)
	}
	doc.Statuses = machine
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 112); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(t, f.r, f.policy(t)); st.Tasks["t3"].Done == nil {
		t.Fatalf("loading the machine undid a Done: %q", st.Tasks["t3"].NotDone)
	}
}

// A machine is checked whole: exits name real statuses, known roles,
// UPPER_SNAKE event names and no negative SLA or wait limit; a final status
// has none.
func TestAMachineWithABadExitIsRefused(t *testing.T) {
	if err := validateStatuses(machine); err != nil {
		t.Fatal(err)
	}
	with := func(tr Transition, ev string) []StatusDef {
		out := append([]StatusDef{}, machine...)
		out[0] = StatusDef{Name: "Todo", Stage: StageOpen, On: map[string]Transition{ev: tr}}
		return out
	}
	bad := map[string][]StatusDef{
		"target":     with(Transition{Target: "Shipped"}, "GO"),
		"role":       with(Transition{Target: "Done", Roles: []string{"boss"}}, "GO"),
		"event name": with(Transition{Target: "Done"}, "go now"),
		"sla":        with(Transition{Target: "Done", SLAHours: -1}, "GO"),
		"wait":       append([]StatusDef{{Name: "Todo", Stage: StageOpen, WaitHours: -1}}, machine[1:]...),
	}
	for name, defs := range bad {
		if err := validateStatuses(defs); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := CheckMove(machine, "Done", Named("Todo"), func(string) bool { return true }); err == nil || !strings.Contains(err.Error(), "final") {
		t.Errorf("a move out of a final status: %v", err)
	}
	if err := CheckMove(machine, "Shipped", Named("Todo"), func(string) bool { return true }); err == nil {
		t.Error("a move from a status the workflow lacks passed")
	}
	if err := CheckMove(DefaultStatuses, "Done", Named("Backlog"), func(string) bool { return false }); err != nil {
		t.Errorf("a workflow without exits constrained a move: %v", err)
	}
}
