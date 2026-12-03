package gate

import (
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A filing that brings its name (an import) reserves it, and the name then
// finds the task wherever a task id is taken; a filing without one gets no
// name, since tafereel numbers nothing itself.
func TestAFilingKeepsTheNameItBrings(t *testing.T) {
	g, s := batchFixture(t)
	e := file("t2", "")
	e.Key = "ACME-4131"
	w, err := g.Append(s, e)
	if err != nil {
		t.Fatal(err)
	}
	if w.Key != "ACME-4131" || g.TaskID("ACME-4131") != "t2" {
		t.Fatalf("filed as %q; ACME-4131 names %q", w.Key, g.TaskID("ACME-4131"))
	}
	if got := g.TaskID("t1"); got != "t1" {
		t.Fatalf("a plain id came back as %q", got)
	}
	if w, err := g.Append(s, file("t1", "")); err != nil || w.Key != "" {
		t.Fatalf("an unnamed filing got %q %v", w.Key, err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks["t2"].Key != "ACME-4131" {
		t.Fatalf("t2 folded with key %q", st.Tasks["t2"].Key)
	}
}

// A filing that brings its own name (an import) is refused when the name
// already belongs to another task, and nothing is written.
func TestAFilingCannotTakeANameAnotherTaskHolds(t *testing.T) {
	g, s := batchFixture(t)
	e := file("t1", "")
	e.Key = "ACME-5"
	if _, err := g.Append(s, e); err != nil {
		t.Fatal(err)
	}
	e = file("t2", "")
	e.Key = "ACME-5"
	if _, err := g.Append(s, e); err == nil {
		t.Fatal("a second task took ACME-5")
	}
	st, _ := g.Read()
	if st.Tasks["t2"] != nil {
		t.Fatal("the refused filing was written")
	}
	if _, _, err := g.AppendBatch(s, []kernel.Event{e}, 100); err == nil {
		t.Fatal("a batch took ACME-5 for another task")
	}
}
