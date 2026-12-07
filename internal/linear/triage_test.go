package linear

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// An issue in Linear's Triage imports as an open task marked untriaged:
// the import does not queue it, a planner cannot ready it, and an agent
// cannot claim it even where something readied it anyway. Once Linear
// moves it to Backlog, the next import follows it out of Triage, and it
// is queued and claimable like any other.
func TestATriageIssueWaitsUnsortedUntilLinearMovesItOut(t *testing.T) {
	f := setup(t)
	f.repolicy(t, func(d *kernel.PolicyDoc) {
		d.Statuses = []kernel.StatusDef{
			{Name: "Triage", Stage: kernel.StageTriage},
			{Name: "Backlog", Stage: kernel.StageOpen},
			{Name: "Todo", Stage: kernel.StageOpen},
			{Name: "In Progress", Stage: kernel.StageActive},
			{Name: "Done", Stage: kernel.StageDone},
		}
	})
	is := f.srv.issues[0]
	is["state"] = map[string]any{"type": "triage", "name": "Triage"}
	delete(is, "assignee")
	id := TaskID(is["id"].(string))
	o := Options{Team: "ENG", Full: true, Queue: []string{"Triage", "Backlog", "Todo"}}
	rep, err := f.run(t, o)
	if err != nil {
		t.Fatal(err)
	}
	if tk := f.state(t).Tasks[id]; tk == nil || !tk.Untriaged || tk.Status != "Triage" {
		t.Fatalf("a triage issue imported as status %q untriaged %v; omitted %v statuses %d", tk.Status, tk.Untriaged, rep.Omitted, rep.Statuses)
	}
	if slices.Contains(rep.Queued, id) {
		t.Fatal("the import queued an untriaged task")
	}
	if b := view.Backlog(f.state(t), nil, nil, nil, "", kernel.StatusesOf(f.pol), 0, 8000).Text; !strings.Contains(b, id+" untriaged (in Triage") || !strings.Contains(b, "1 untriaged") {
		t.Fatalf("the backlog does not mark it:\n%s", b)
	}
	g := f.gate(t, f.plan.Agent)
	if err := g.Ready(f.plan, id, "", 2, g.Now()); !errors.Is(err, kernel.ErrUntriaged) {
		t.Fatalf("a planner readied an untriaged task: %v", err)
	}
	// Readied around the gate, it is still not taken.
	if err := f.r.MakeReady(f.pol, f.plan, id, "", 2, g.Now()); err != nil {
		t.Fatal(err)
	}
	w := f.gate(t, f.work.Agent)
	if _, err := w.Claim(f.work, id, 600, w.Now()); !errors.Is(err, kernel.ErrUntriaged) {
		t.Fatalf("a worker claimed an untriaged task: %v", err)
	}
	if l, err := w.Next(f.work, kernel.Pick{}, 600, w.Now()); err == nil || !strings.Contains(err.Error(), "1 wait to be sorted out of triage") {
		t.Fatalf("next handed out an untriaged task, or did not say it waits for sorting: %+v %v", l, err)
	}
	// The export says untriaged, not ready, so a view built from it does
	// not offer the task.
	ex := view.ExportOf(f.state(t), nil, []kernel.Lease{{Task: id, State: "ready"}}, view.Filter{})
	for _, et := range ex.Tasks {
		if et.ID == id && et.Status != "untriaged" {
			t.Fatalf("the export calls a readied untriaged task %q", et.Status)
		}
	}
	if ex.Totals["ready"] != 0 || ex.Totals["untriaged"] != 1 {
		t.Fatalf("export totals %v", ex.Totals)
	}
	if err := f.r.UnreadyAll(f.pol, f.plan, []string{id}, g.Now()); err != nil {
		t.Fatal(err)
	}

	is["state"] = map[string]any{"type": "backlog", "name": "Backlog"}
	is["updatedAt"] = "2026-12-02T00:00:00.000Z"
	if rep, err = f.run(t, o); err != nil {
		t.Fatal(err)
	}
	if tk := f.state(t).Tasks[id]; tk.Untriaged || tk.Status != "Backlog" {
		t.Fatalf("after Linear sorted it: untriaged=%v status=%q", tk.Untriaged, tk.Status)
	}
	if !slices.Contains(rep.Queued, id) {
		t.Fatalf("a sorted task was not queued: %v", rep.Queued)
	}
	if _, err := w.Claim(f.work, id, 600, w.Now()); err != nil {
		t.Fatalf("a sorted task cannot be claimed: %v", err)
	}
}

// Linear's triage state is the workflow's triage status whatever the team
// calls it. A sorted task Linear sends back to triage after tafereel last
// moved it waits there again; a move tafereel made after Linear's, not yet
// pushed, stands, and so does any move against an issue with no state
// history to date Linear's.
func TestLinearsTriageIsMatchedByTypeAndASendBackRetriages(t *testing.T) {
	fill := Fill{Statuses: []kernel.StatusDef{
		{Name: "Triage", Stage: kernel.StageTriage},
		{Name: "Todo", Stage: kernel.StageOpen},
		{Name: "Done", Stage: kernel.StageDone},
	}}
	issue := func(typ, name, started string) Issue {
		var is Issue
		h := `[]`
		if started != "" {
			h = fmt.Sprintf(`[{"startedAt":%q}]`, started)
		}
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"state":{"type":%q,"name":%q},"stateHistory":{"nodes":%s}}`, typ, name, h)), &is); err != nil {
			t.Fatal(err)
		}
		return is
	}
	to := func(es []kernel.Event) string {
		if len(es) != 1 {
			return fmt.Sprint(len(es), " events")
		}
		return es[0].Status
	}
	renamed := issue("triage", "Inbox", "2026-12-01T10:00:00.000Z")
	if es, m := fill.statusEvents(&kernel.Task{Status: "Triage", Untriaged: true}, "t1", renamed); es != nil || m != "" {
		t.Errorf("a renamed triage state moved an untriaged task: %v %q", to(es), m)
	}
	if es, m := fill.statusEvents(&kernel.Task{}, "t1", renamed); to(es) != "Triage" {
		t.Errorf("a triage state named Inbox imported to %s (%q)", to(es), m)
	}
	sorted := &kernel.Task{Status: "Todo", StatusAt: parse("2026-12-01T09:00:00.000Z").Unix()}
	if es, _ := fill.statusEvents(sorted, "t1", renamed); to(es) != "Triage" {
		t.Errorf("Linear sent a sorted task back to triage and tafereel kept it sorted: %s", to(es))
	}
	later := &kernel.Task{Status: "Todo", StatusAt: parse("2026-12-01T11:00:00.000Z").Unix()}
	if es, _ := fill.statusEvents(later, "t1", renamed); es != nil {
		t.Errorf("a tafereel move after Linear's was undone: %s", to(es))
	}
	if es, _ := fill.statusEvents(sorted, "t1", issue("triage", "Triage", "")); es != nil {
		t.Errorf("an issue with no state history re-triaged a sorted task: %s", to(es))
	}
	if es, _ := fill.statusEvents(sorted, "t1", issue("unstarted", "Todo", "2026-12-01T10:00:00.000Z")); es != nil {
		t.Errorf("a later Linear move that is not triage overwrote tafereel's status: %s", to(es))
	}
	if es, _ := fill.statusEvents(&kernel.Task{Status: "Todo", StatusAt: sorted.StatusAt, Done: &kernel.Verdict{}}, "t1", renamed); es != nil {
		t.Errorf("a done task was sent back to triage: %s", to(es))
	}
}

// An issue the push created for a task an agent filed and readied sits in
// Linear's default state, Triage, from its creation, which is after the
// task was readied. Nobody sent it back, so the import leaves tafereel's
// status; once someone moves it to Triage later, it retriages as before.
func TestAnIssueStillInTheTriageItWasCreatedInLeavesTafereelsStatus(t *testing.T) {
	fill := Fill{Statuses: []kernel.StatusDef{
		{Name: "Triage", Stage: kernel.StageTriage},
		{Name: "Todo", Stage: kernel.StageOpen},
	}}
	issue := func(created, started string) Issue {
		var is Issue
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"createdAt":%q,"state":{"type":"triage","name":"Triage"},"stateHistory":{"nodes":[{"startedAt":%q}]}}`, created, started)), &is); err != nil {
			t.Fatal(err)
		}
		return is
	}
	readied := &kernel.Task{Status: "Todo", StatusAt: parse("2026-12-07T16:55:00.000Z").Unix()}
	if es, _ := fill.statusEvents(readied, "t1", issue("2026-12-07T17:00:05.000Z", "2026-12-07T17:00:05.000Z")); es != nil {
		t.Errorf("the Triage a pushed issue was created in sent the readied task back: %d events", len(es))
	}
	if es, _ := fill.statusEvents(readied, "t1", issue("2026-12-07T17:00:05.000Z", "2026-12-07T17:30:00.000Z")); len(es) != 1 || es[0].Status != "Triage" {
		t.Errorf("a later move to Triage did not retriage the task: %v", es)
	}
}
