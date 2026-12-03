package view

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Export carries an objective's target day and milestones, so a person's
// view can draw a timeline; an objective without them carries neither key.
func TestExportCarriesAnObjectivesTargetAndMilestones(t *testing.T) {
	st := kernel.FoldWith(nil, kernel.Opts{})
	objs := map[string]kernel.Objective{
		"ship":  {V: 1, Title: "ship", Target: "2027-03-31", Milestones: []kernel.Milestone{{Name: "Beta", Date: "2027-01-15"}}},
		"plain": {V: 1, Title: "plain"},
	}
	ex := ExportOf(st, objs, nil, Filter{})
	b, _ := json.Marshal(ex.Objectives)
	if !strings.Contains(string(b), `"id":"ship","title":"ship","target":"2027-03-31","milestones":[{"name":"Beta","date":"2027-01-15"}]`) {
		t.Fatalf("export objectives: %s", b)
	}
	if strings.Count(string(b), `"target"`) != 1 || strings.Count(string(b), `"milestones"`) != 1 {
		t.Fatalf("an undated objective carried dates: %s", b)
	}
	if p := ObjectivePreview("ship", objs["plain"], true, objs["ship"], st); !strings.Contains(p, "target: none -> 2027-03-31") || !strings.Contains(p, "milestones: none -> Beta=2027-01-15") {
		t.Fatalf("preview:\n%s", p)
	}
}
