package mcpserver

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// A worker releases with a handoff that names no commit and no line. The
// next brief still shows how many done-when lines are ticked, which are
// open, and the commits the evidence cites, newest first and each once,
// above the handoff; the handoff stored is the worker's own text, and the
// record line outlasts a cap that cuts the rest.
func TestAHandoffCarriesTheTasksCitedCommitsAndOpenLinesWithoutTheAgentWritingThem(t *testing.T) {
	f := newFixture(t)
	file := kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t9", Sections: map[string]string{
		"spec":      "do t9 " + strings.Repeat("with care ", 200),
		"done-when": "- [x] the parser reads it · commit:aaaaaaa1111\n- [ ] the writer writes it\n- [ ] the docs say so",
	}}
	if _, err := f.repo.Append(f.planner, 0, file, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.MakeReady(f.keys, f.planner, "t9", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	ws, _ := connect(t, f)
	if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t9"}); r.IsError {
		t.Fatal(body(r))
	}
	for _, ref := range []string{"commit:aaaaaaa1111", "commit:bbbbbbb2222", "", "commit:aaaaaaa1111", "commit:ccccccc3333"} {
		if r := call(t, ws, "tafereel_evidence", map[string]any{"text": "ran it", "ref": ref}); r.IsError {
			t.Fatal(body(r))
		}
	}
	const handoff = "parser done; the rest is plain"
	if r := call(t, ws, "tafereel_release", map[string]any{"handoff": handoff}); r.IsError {
		t.Fatal(body(r))
	}
	want := "record: done-when 1 of 3 ticked; commits cited, newest first: ccccccc3333, aaaaaaa1111, bbbbbbb2222; open:\n- [ ] the writer writes it\n- [ ] the docs say so\n"
	b := body(call(t, ws, "tafereel_brief", map[string]any{"task": "t9"}))
	rec, hand := strings.Index(b, want), strings.Index(b, "handoff 1 of 1")
	if rec < 0 || hand < rec {
		t.Fatalf("the record does not stand above the handoff:\n%s", b)
	}
	st, _, err := kernel.NewReader(f.repo, f.keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	task := st.Tasks["t9"]
	if hs := task.Handoffs; len(hs) != 1 || hs[0].Text != handoff {
		t.Fatalf("the stored handoff is not the worker's own text: %+v", hs)
	}
	if cut := view.Brief(task, nil, 1000); !strings.Contains(cut.Text, want) || len(cut.Omitted) == 0 {
		t.Fatalf("a cut brief lost the record (omitted %v):\n%s", cut.Omitted, cut.Text)
	}
}
