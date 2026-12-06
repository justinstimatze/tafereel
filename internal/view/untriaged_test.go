package view

import (
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// An untriaged task reads untriaged in the export even when a ready marker
// survives, is counted apart from ready, and sorts after the work an agent
// can take, so a capped export never shows it in place of real ready work.
func TestTheExportCallsAnUntriagedTaskUntriagedAndSortsItAfterReadyWork(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"a-unsorted": {ID: "a-unsorted", Status: "Triage", Untriaged: true},
		"b-ready":    {ID: "b-ready"},
	}}
	leases := []kernel.Lease{{Task: "a-unsorted", State: "ready", Priority: 9}, {Task: "b-ready", State: "ready"}}
	ex := ExportOf(st, nil, leases, Filter{})
	if len(ex.Tasks) != 2 || ex.Tasks[0].ID != "b-ready" || ex.Tasks[1].Status != "untriaged" {
		t.Fatalf("order and status: %+v", ex.Tasks)
	}
	if ex.Totals["ready"] != 1 || ex.Totals["untriaged"] != 1 {
		t.Fatalf("totals %v", ex.Totals)
	}
}
