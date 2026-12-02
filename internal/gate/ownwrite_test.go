package gate

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// What an agent writes is not news to it: after a patch, evidence or a
// handoff of its own, its next diff is empty. A patch that lands contested
// is still news, and is shown as a contest, never as the section moving to it.
func TestAnAgentsOwnWritesAreNotNewsToIt(t *testing.T) {
	g, s := batchFixture(t)
	st, err := view.OpenStore(g.Repo.Dir, s.Agent)
	if err != nil {
		t.Fatal(err)
	}
	g.Store = st
	g.Now = func() int64 { return 50 }
	if _, err := g.Append(s, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(s, "t1", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Claim(s, "t1", 600, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Missed("t1"); err != nil { // the agent reads the task
		t.Fatal(err)
	}
	cur, _ := g.Read()
	base := cur.Tasks["t1"].Sections["done-when"].Current.ID
	for _, e := range []kernel.Event{
		{Kind: kernel.KindPatch, Task: "t1", Section: "done-when", Base: base, Text: "- [x] it works · pr:1"},
		{Kind: kernel.KindEvidence, Task: "t1", Text: "ran it"},
		{Kind: kernel.KindHandoff, Task: "t1", Text: "over to you"},
	} {
		if _, err := g.Append(s, e); err != nil {
			t.Fatal(err)
		}
		if m, err := g.Missed("t1"); err != nil || m != "" {
			t.Fatalf("its own %s came back as news: %q %v", e.Kind, m, err)
		}
	}
	w, err := g.Append(s, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "done-when", Base: base, Text: "- [ ] stale"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := g.Missed("t1")
	if err != nil || !strings.Contains(m, w.ID[:12]) || strings.Contains(m, "was "+w.ID) {
		t.Fatalf("a contested patch of its own was not shown as a contest: %q %v", m, err)
	}
}

// An agent's own claim and renew are not news to it either: after reading a
// task, claiming it and renewing the lease, its next write reports nothing
// missed. Another agent's move of the lease still is.
func TestAWritesMissedNoteNeverListsTheWritersOwnLeaseMoves(t *testing.T) {
	g, s := batchFixture(t)
	st, err := view.OpenStore(g.Repo.Dir, s.Agent)
	if err != nil {
		t.Fatal(err)
	}
	g.Store = st
	g.Now = func() int64 { return 50 }
	if _, err := g.Append(s, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(s, "t1", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Missed("t1"); err != nil { // the agent reads the ready task
		t.Fatal(err)
	}
	if _, err := g.Claim(s, "t1", 600, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Renew(s, "t1", 600, 30); err != nil {
		t.Fatal(err)
	}
	w, err := g.Append(s, kernel.Event{Kind: kernel.KindEvidence, Task: "t1", Text: "ran it"})
	if err != nil || w.Missed != "" {
		t.Fatalf("its own claim and renew came back as missed: %q %v", w.Missed, err)
	}
	if _, err := g.Repo.Renew(s, "t1", 600, 40, g.Auth); err != nil { // a move it never read
		t.Fatal(err)
	}
	if _, err := g.Renew(s, "t1", 600, 50); err != nil { // its own move on top of it
		t.Fatal(err)
	}
	if m, err := g.Missed("t1"); err != nil || !strings.Contains(m, "lease: claimed") {
		t.Fatalf("a lease move it had not read was hidden by its own renew: %q %v", m, err)
	}
}
