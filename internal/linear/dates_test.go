package linear

import (
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// datedProject gives every issue in the fixture's project the project's
// target date and milestones, out of date order, and puts ENG-1 in Beta.
func datedProject(f *fixture, target string, ms ...map[string]any) {
	f.srv.mu.Lock()
	defer f.srv.mu.Unlock()
	for _, is := range f.srv.issues {
		if p, ok := is["project"].(map[string]any); ok {
			p["targetDate"] = target
			p["projectMilestones"] = map[string]any{"nodes": ms}
		}
		if is["identifier"] == "ENG-1" {
			is["projectMilestone"] = map[string]any{"name": "Beta"}
		}
	}
}

// An import makes a Linear project's target date and milestone dates the
// objective's, in date order with undated last, and fills a task's
// milestone from its issue.
func TestTheImportFillsAnObjectivesTargetAndMilestoneDates(t *testing.T) {
	f := setup(t)
	datedProject(f, "2027-03-31",
		map[string]any{"name": "GA", "targetDate": "2027-03-01"},
		map[string]any{"name": "Someday", "targetDate": nil},
		map[string]any{"name": "Beta", "targetDate": "2027-01-15"},
		map[string]any{"name": "beta", "targetDate": "2027-01-20"})
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	objs, err := f.r.Objectives(f.pol)
	if err != nil {
		t.Fatal(err)
	}
	o := objs[ObjectiveID(projectID)]
	want := []kernel.Milestone{{Name: "Beta", Date: "2027-01-15"}, {Name: "GA", Date: "2027-03-01"}, {Name: "Someday"}}
	if o.Target != "2027-03-31" || len(o.Milestones) != len(want) {
		t.Fatalf("objective %+v", o)
	}
	for i := range want {
		if o.Milestones[i] != want[i] {
			t.Fatalf("milestones %+v, want %+v", o.Milestones, want)
		}
	}
	if m := f.state(t).Tasks[TaskID(strictID)].Fields["milestone"]; m != "Beta" {
		t.Fatalf("ENG-1's milestone field %q, want Beta", m)
	}
}

// The import follows Linear's date changes on an objective, as it does a
// section's text: a date still equal to what the import last wrote moves
// with Linear, and a date a person edited in tafereel since is kept.
func TestTheImportFollowsLinearsDateChangesUnlessADateWasEditedInTafereel(t *testing.T) {
	f := setup(t)
	id := ObjectiveID(projectID)
	get := func() kernel.Objective {
		objs, err := f.r.Objectives(f.pol)
		if err != nil {
			t.Fatal(err)
		}
		return objs[id]
	}
	datedProject(f, "2027-03-31")
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	datedProject(f, "2027-04-30", map[string]any{"name": "Beta", "targetDate": "2027-01-15"})
	if rep, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil || len(rep.Objectives) != 1 {
		t.Fatalf("second import %+v %v", rep, err)
	}
	if o := get(); o.Target != "2027-04-30" || len(o.Milestones) != 1 || o.Milestones[0].Date != "2027-01-15" || o.Title != "Faster checkout" {
		t.Fatalf("Linear's moved target and new milestone were not taken: %+v", o)
	}
	if rep, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil || len(rep.Objectives) != 0 {
		t.Fatalf("an unchanged import rewrote the objective: %+v %v", rep, err)
	}
	datedProject(f, "2027-05-31", map[string]any{"name": "Beta", "targetDate": "2027-01-15"})
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	if o := get(); o.Target != "2027-05-31" {
		t.Fatalf("Linear's second move of the target was not taken: %+v", o)
	}
	edited := get()
	edited.Target = "2027-05-15"
	if _, err := f.r.WriteObjective(f.pat, id, edited, f.pol, 0); err != nil {
		t.Fatal(err)
	}
	datedProject(f, "2027-06-30", map[string]any{"name": "Beta", "targetDate": "2027-02-01"})
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	if o := get(); o.Target != "2027-05-15" || o.Milestones[0].Date != "2027-02-01" {
		t.Fatalf("after a person moved the target in tafereel: %+v, want the target kept and the milestone following Linear", o)
	}
}

// An objective a person wrote under the id a Linear project would map to,
// without the project's ref, never takes the project's dates.
func TestTheImportLeavesDatesOffAnObjectiveWithoutTheProjectsRef(t *testing.T) {
	f := setup(t)
	id := ObjectiveID(projectID)
	if _, err := f.r.WriteObjective(f.pat, id, kernel.Objective{V: 1, Title: "mine"}, f.pol, 0); err != nil {
		t.Fatal(err)
	}
	datedProject(f, "2027-03-31", map[string]any{"name": "Beta", "targetDate": "2027-01-15"})
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	objs, _ := f.r.Objectives(f.pol)
	if o := objs[id]; o.Title != "mine" || o.Target != "" || len(o.Milestones) != 0 {
		t.Fatalf("a person's objective took Linear's dates: %+v", o)
	}
}

// When Linear moves one date the import's version carries a person's edit
// to the other, and that edit is not taken as Linear's: a later move of
// that date in Linear still leaves the person's value.
func TestALinearMoveOfOneDateNeverMarksAPersonsEditToTheOtherAsLinears(t *testing.T) {
	f := setup(t)
	id := ObjectiveID(projectID)
	get := func() kernel.Objective {
		objs, err := f.r.Objectives(f.pol)
		if err != nil {
			t.Fatal(err)
		}
		return objs[id]
	}
	datedProject(f, "2027-03-31", map[string]any{"name": "Beta", "targetDate": "2027-01-15"})
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	edited := get()
	edited.Target = "2027-05-15"
	if _, err := f.r.WriteObjective(f.pat, id, edited, f.pol, 0); err != nil {
		t.Fatal(err)
	}
	datedProject(f, "2027-03-31", map[string]any{"name": "Beta", "targetDate": "2027-02-01"})
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	if o := get(); o.Target != "2027-05-15" || o.Milestones[0].Date != "2027-02-01" {
		t.Fatalf("after Linear moved the milestone: %+v", o)
	}
	datedProject(f, "2027-09-30", map[string]any{"name": "Beta", "targetDate": "2027-02-01"})
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	if o := get(); o.Target != "2027-05-15" {
		t.Fatalf("Linear's later target move replaced the person's edit: %+v", o)
	}
}
