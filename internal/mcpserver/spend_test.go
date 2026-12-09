package mcpserver

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// A worker reports what its work cost on its evidence and again on its
// release. Stats sums both under the task's objective, as the agent's own
// account; the handoff keeps only the worker's words, and a spend below
// zero, or on anything but evidence, is refused.
func TestReportedSpendSumsIntoStatsPerObjective(t *testing.T) {
	f := newFixture(t, "t1")
	if _, err := f.repo.Append(f.planner, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t2", Objective: "o1", Sections: map[string]string{"spec": "s"}}, 0); err != nil {
		t.Fatal(err)
	}
	ws, _ := connect(t, f)
	if r := call(t, ws, "tafereel_evidence", map[string]any{"task": "t2", "text": "looked", "spent_tokens": 700}); r.IsError {
		t.Fatal(body(r))
	}
	if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatal(body(r))
	}
	if r := call(t, ws, "tafereel_evidence", map[string]any{"text": "ran the suite", "spent_tokens": 12000, "spent_usd": 0.25}); r.IsError {
		t.Fatal(body(r))
	}
	if r := call(t, ws, "tafereel_evidence", map[string]any{"text": "a refund", "spent_tokens": -5}); !r.IsError {
		t.Fatal("a spend below zero was accepted")
	}
	const handoff = "suite green; docs left"
	if r := call(t, ws, "tafereel_release", map[string]any{"handoff": handoff, "spent_tokens": 3000, "spent_usd": 0.1}); r.IsError {
		t.Fatal(body(r))
	}
	st, _, err := kernel.NewReader(f.repo, f.keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	if hs := st.Tasks["t1"].Handoffs; len(hs) != 1 || hs[0].Text != handoff {
		t.Fatalf("handoffs: %+v", hs)
	}
	s := view.StatsOf(st, nil, 0, "")
	if got, want := s.Spent[""], (kernel.Cost{Tokens: 15000, MicroUSD: 350000}); got != want {
		t.Fatalf("spent %+v, want %+v", got, want)
	}
	if got := s.Spent["o1"]; got != (kernel.Cost{Tokens: 700}) {
		t.Fatalf("o1 spent %+v", got)
	}
	if txt := s.Text(); !strings.Contains(txt, "reported spend, the agents' own account: 15700 tokens, $0.35; by objective: (none) 15000 tokens, $0.35, o1 700 tokens, $0.00") {
		t.Fatalf("stats text:\n%s", txt)
	}
	if s := view.StatsOf(st, nil, 0, "someone-else"); s.Spent != nil {
		t.Fatalf("another agent's stats count w1's spend: %+v", s.Spent)
	}
	for name, e := range map[string]kernel.Event{
		"a comment carrying a spend": {V: 1, Kind: kernel.KindComment, Task: "t1", Text: "x", Spent: &kernel.Cost{Tokens: 1}},
		"negative dollars":           {V: 1, Kind: kernel.KindEvidence, Task: "t1", Text: "x", Spent: &kernel.Cost{MicroUSD: -1}},
		"a spend of nothing":         {V: 1, Kind: kernel.KindEvidence, Task: "t1", Text: "x", Spent: &kernel.Cost{}},
	} {
		if err := e.Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// A window opening after the evidence counts none of its spend.
	late := st.Tasks["t1"].Evidence[len(st.Tasks["t1"].Evidence)-1].At + 1
	if s := view.StatsOf(st, nil, late, ""); s.Spent != nil {
		t.Fatalf("spend before the window was counted: %+v", s.Spent)
	}
}

// A release retried after its spend landed and its handoff was refused
// reports that spend once, even from a server started since; the next
// lease's release reports its own again.
func TestARetriedReleaseCountsItsSpendOnce(t *testing.T) {
	f := newFixture(t, "t1")
	ws, _ := connect(t, f)
	spend := map[string]any{"spent_tokens": 3000, "spent_usd": 0.1}
	release := func(reason string) bool {
		args := map[string]any{"handoff": "half done", "reason": reason}
		for k, v := range spend {
			args[k] = v
		}
		return !call(t, ws, "tafereel_release", args).IsError
	}
	for stint := 1; stint <= 2; stint++ {
		if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
			t.Fatal(body(r))
		}
		if release("bored") {
			t.Fatal("an unknown reason was accepted")
		}
		if stint == 2 {
			ws, _ = connect(t, f) // the retry comes from a restarted server
		}
		if !release("tooling-failed") {
			t.Fatal("the retried release was refused")
		}
		st, _, err := kernel.NewReader(f.repo, f.keys).Read()
		if err != nil {
			t.Fatal(err)
		}
		want := kernel.Cost{Tokens: 3000 * int64(stint), MicroUSD: 100000 * int64(stint)}
		if got := view.StatsOf(st, nil, 0, "").Spent[""]; got != want {
			t.Fatalf("after stint %d: spent %+v, want %+v", stint, got, want)
		}
	}
}
