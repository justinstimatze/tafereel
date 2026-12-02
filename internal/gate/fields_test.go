package gate

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Moving someone else's assignment is refused before anything is written,
// with what holds it, and goes through with take_over.
func TestAFieldsWriteCannotTakeSomeoneElsesTaskWithoutTakeOver(t *testing.T) {
	g, s := batchFixture(t)
	if _, err := g.Append(s, file("t2", "")); err != nil {
		t.Fatal(err)
	}
	set := func(v string, take bool) error {
		_, err := g.Append(s, kernel.Event{Kind: kernel.KindFields, Task: "t2", Set: map[string]string{"assignee": v}, TakeOver: take})
		return err
	}
	if err := set("ana", false); err != nil {
		t.Fatal(err)
	}
	before, _ := g.Read()
	n := len(before.Activity)
	err := set("bob", false)
	if err == nil || !strings.Contains(err.Error(), "assignee is ana") {
		t.Fatalf("took ana's task: %v", err)
	}
	after, _ := g.Read()
	if len(after.Activity) != n || len(after.Orphans) != len(before.Orphans) {
		t.Fatal("the refused write was written")
	}
	if err := set("bob", true); err != nil {
		t.Fatal(err)
	}
	if st, _ := g.Read(); st.Tasks["t2"].Fields["assignee"] != "bob" {
		t.Fatalf("take_over did not move it: %v", st.Tasks["t2"].Fields)
	}
}

// A fields write that goes through says every field the task now has, what
// it set, added and removed included, so the writer knows it took without
// reading the task again.
func TestAFieldsWriteSaysTheFieldsItLeaves(t *testing.T) {
	g, s := batchFixture(t)
	if _, err := g.Append(s, file("t3", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(s, kernel.Event{Kind: kernel.KindFields, Task: "t3", Set: map[string]string{"priority": "high"}, Add: map[string][]string{"labels": {"bug", "ui"}}}); err != nil {
		t.Fatal(err)
	}
	w, err := g.Append(s, kernel.Event{Kind: kernel.KindFields, Task: "t3", Set: map[string]string{"cycle": "10", "assignee": "justin"}, Remove: map[string][]string{"labels": {"ui"}}})
	if err != nil {
		t.Fatal(err)
	}
	note := strings.Join(w.Notes, "; ")
	if want := "fields now: assignee justin · cycle 10 · priority high · labels bug"; !strings.Contains(note, want) {
		t.Fatalf("note %q does not say %q", note, want)
	}
	w, err = g.Append(s, kernel.Event{Kind: kernel.KindFields, Task: "t3", Set: map[string]string{"cycle": "", "assignee": "", "priority": ""}, Remove: map[string][]string{"labels": {"bug"}}, TakeOver: true})
	if err != nil {
		t.Fatal(err)
	}
	if note := strings.Join(w.Notes, "; "); !strings.Contains(note, "fields now: none") {
		t.Fatalf("clearing every field says %q", note)
	}
	if st, _ := g.Read(); st.Tasks["t3"].Fields != nil {
		t.Fatalf("the reply ran ahead of the fold: %v", st.Tasks["t3"].Fields)
	}
}
