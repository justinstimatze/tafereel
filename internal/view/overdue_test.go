package view

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A task that has sat in its status past that status's wait limit is
// overdue: the backlog lists overdue tasks first, most overdue first, and
// says by how much; the export carries overdue_hours. A status with no
// wait_hours takes the shortest sla_hours on its exits. With no clock the
// export marks nothing, so it stays the same bytes.
func TestATaskPastItsStatussWaitLimitIsListedOverdueFirst(t *testing.T) {
	const h = 3600
	now := int64(1000 * h)
	defs := []kernel.StatusDef{
		{Name: "Todo", Stage: kernel.StageOpen},
		{Name: "In Progress", Stage: kernel.StageActive},
		{Name: "In Review", Stage: kernel.StageActive, WaitHours: 24},
		{Name: "Merged", Stage: kernel.StageActive, On: map[string]kernel.Transition{
			"WALK": {Target: "Done", SLAHours: 10}, "SKIP": {Target: "Done", SLAHours: 48}}},
		{Name: "Done", Stage: kernel.StageDone},
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"stuck":  {ID: "stuck", Status: "In Review", StatusAt: now - 50*h, LastAt: now - 1*h},
		"late":   {ID: "late", Status: "In Review", StatusAt: now - 30*h, LastAt: now - 2*h},
		"walk":   {ID: "walk", Status: "Merged", StatusAt: now - 11*h, LastAt: now - 3*h},
		"fresh":  {ID: "fresh", Status: "In Review", StatusAt: now - 2*h, LastAt: now - 90*h},
		"nolim":  {ID: "nolim", Status: "In Progress", StatusAt: now - 500*h, LastAt: now - 80*h},
		"closed": {ID: "closed", Status: "In Review", StatusAt: now - 99*h, LastAt: now - 99*h, Closed: &kernel.Entry{Text: "x"}},
	}}
	r := Backlog(st, nil, nil, nil, "", defs, now, BacklogMax)
	var order []string
	for _, l := range strings.Split(r.Text, "\n") {
		if id, _, ok := strings.Cut(l, " unqueued"); ok && !strings.Contains(id, " ") {
			order = append(order, id)
		}
	}
	if strings.Join(order, ",") != "stuck,late,walk,fresh,nolim" {
		t.Fatalf("backlog order %v:\n%s", order, r.Text)
	}
	if !strings.Contains(r.Text, "3 overdue in their status first") || !strings.Contains(r.Text, "stuck unqueued overdue=26h in In Review") ||
		!strings.Contains(r.Text, "walk unqueued overdue=1h in Merged") || strings.Contains(r.Text, "fresh unqueued overdue") {
		t.Fatalf("backlog does not say which are overdue and by how much:\n%s", r.Text)
	}

	over := map[string]int64{}
	for _, et := range ExportOf(st, nil, nil, Filter{Statuses: defs, Now: now}).Tasks {
		over[et.ID] = et.Overdue
	}
	if over["stuck"] != 26 || over["late"] != 6 || over["walk"] != 1 || over["fresh"] != 0 || over["nolim"] != 0 || over["closed"] != 0 {
		t.Fatalf("export overdue_hours: %v", over)
	}
	for _, et := range ExportOf(st, nil, nil, Filter{Statuses: defs}).Tasks {
		if et.Overdue != 0 {
			t.Fatalf("an export with no clock marked %s overdue", et.ID)
		}
	}
}
