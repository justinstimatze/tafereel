package linear

import (
	"errors"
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
	if b := view.Backlog(f.state(t), nil, nil, nil, "", kernel.StatusesOf(f.pol), 0, 8000).Text; !strings.Contains(b, id+" unqueued untriaged (in Triage") {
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
	if l, err := w.Next(f.work, kernel.Pick{}, 600, w.Now()); err == nil {
		t.Fatalf("next handed out an untriaged task: %+v", l)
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
