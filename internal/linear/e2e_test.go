package linear

import (
	"slices"
	"testing"

	"github.com/justinstimatze/tafereel/internal/gate"
	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// The whole loop on an imported issue, through the same gate the CLI and
// the MCP server use: a worker claims it, records evidence, ticks its
// done-when and releases it;
// a verifier reads it and verifies it; the verifier's push leaves the issue
// Done in Linear, and a second push writes nothing more. Until the verify,
// a push moves the issue nowhere near Done.
func TestAVerifiedImportedTaskEndsDoneInLinearAfterAPush(t *testing.T) {
	f := setup(t)
	delete(f.srv.byID(plainID), "assignee") // nobody's, so an agent may take it
	if _, err := f.run(t, Options{Team: "ENG", Queue: []string{"todo"}}); err != nil {
		t.Fatal(err)
	}
	// The fake stamps every state move at edited; the loop runs after it,
	// as a verify runs after the push that moved the issue to In Progress.
	now := parse(edited).Unix() + 60
	gateFor := func(s kernel.Signer) gate.Gate {
		st, err := view.OpenStore(f.r.Dir, s.Agent)
		if err != nil {
			t.Fatal(err)
		}
		rd := kernel.NewReader(f.r, f.pol)
		return gate.Gate{Repo: f.r, Auth: f.pol, Store: st, Now: func() int64 { return now }, Read: func() (*kernel.State, error) { s, _, err := rd.Read(); return s, err }}
	}
	task := TaskID(plainID)
	work, ver := gateFor(f.work), gateFor(f.ver)

	if _, err := work.Claim(f.work, task, 3600, now); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := work.Append(f.work, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: task, Text: "the widget loads after first paint", Ref: "run:ci-6100"}); err != nil {
		t.Fatalf("evidence: %v", err)
	}
	dw := f.state(t).Tasks[task].Sections["done-when"].Current
	if _, err := work.Append(f.work, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: task, Section: "done-when", Base: dw.ID,
		Text: "- [x] first paint no longer waits on it · run:ci-6100"}); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if err := work.Release(f.work, task, "deferred behind the fold; check the paint trace", now+1); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", For: f.work.Agent, Since: now - 10}); err != nil {
		t.Fatal(err)
	}
	if typ := f.srv.byID(plainID)["state"].(map[string]any)["type"]; typ == "completed" {
		t.Fatal("the issue was Done in Linear before anyone verified it")
	}

	if _, err := ver.Missed(task); err != nil { // the verifier reads the task
		t.Fatal(err)
	}
	if _, err := ver.Verify(f.ver, task, now+2, false); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if f.state(t).Tasks[task].Done == nil {
		t.Fatal("the verify did not make the task Done")
	}
	before := len(f.srv.writes)
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", For: f.ver.Agent, Since: now - 10}); err != nil {
		t.Fatal(err)
	}
	if st := f.srv.byID(plainID)["state"].(map[string]any); st["type"] != "completed" || !slices.Contains(f.srv.writes[before:], "state ENG-2 Done") {
		t.Fatalf("after the verifier's push: state %v, writes %v", st, f.srv.writes[before:])
	}
	before = len(f.srv.writes)
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", For: f.ver.Agent, Since: now - 10}); err != nil || len(f.srv.writes) != before {
		t.Fatalf("a second push wrote %v %v", f.srv.writes[before:], err)
	}
}
