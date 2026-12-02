package kernel

import (
	"strings"
	"testing"
)

// An objective carries a target day and dated milestones, signed with it;
// a malformed date, a twice-named milestone or an unnamed one is refused.
func TestAnObjectiveCarriesATargetDateAndMilestonesAndRefusesMalformedOnes(t *testing.T) {
	f := newFleet(t, nil)
	pol := f.policy(t)
	ms := []Milestone{{Name: "Beta", Date: "2027-01-15"}, {Name: "GA", Date: "2027-03-01"}, {Name: "Later"}}
	if _, err := f.r.WriteObjective(f.people["justin"], "ship", Objective{V: 1, Title: "ship it", Target: "2027-03-31", Milestones: ms}, pol, 20); err != nil {
		t.Fatal(err)
	}
	got, err := f.r.Objectives(pol)
	if err != nil {
		t.Fatal(err)
	}
	if o := got["ship"]; o.Target != "2027-03-31" || len(o.Milestones) != 3 || o.Milestones[1] != ms[1] || o.Milestones[2].Date != "" || len(o.Unknown) != 0 {
		t.Fatalf("dates did not round-trip: %+v", o)
	}
	for _, c := range []struct {
		o    Objective
		want string
	}{
		{Objective{V: 1, Title: "x", Target: "31/03/2027"}, "target"},
		{Objective{V: 1, Title: "x", Milestones: []Milestone{{Name: "Beta", Date: "2027-02-30"}}}, "not YYYY-MM-DD"},
		{Objective{V: 1, Title: "x", Milestones: []Milestone{{Name: "Beta"}, {Name: "beta"}}}, "named twice"},
		{Objective{V: 1, Title: "x", Milestones: []Milestone{{Name: " "}}}, "a name of 1 to 200 bytes"},
	} {
		if _, err := f.r.WriteObjective(f.people["justin"], "bad", c.o, pol, 21); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.o, err, c.want)
		}
	}
}
