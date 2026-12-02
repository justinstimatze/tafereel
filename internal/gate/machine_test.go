package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// Under a workflow that is a state machine, a status the task cannot reach
// from where it stands is refused before anything is written, with the
// exits it has.
func TestASkippedStepIsRefusedBeforeWriting(t *testing.T) {
	g, w := machineGate(t)
	if _, err := g.Append(w, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	_, err := g.SetStatus(w, "t1", "Verify", "", 100)
	if err == nil || !strings.Contains(err.Error(), "CLAIM → In Progress") {
		t.Fatalf("Todo to Verify: %v", err)
	}
	st, _ := g.Read()
	if len(st.Activity) != 1 || len(st.Orphans) != 0 {
		t.Fatalf("the refused move was written: %d events, orphans %v", len(st.Activity), st.Orphans)
	}
	if _, err := g.SetStatus(w, "t1", "In Progress", "", 101); err != nil {
		t.Fatal(err)
	}
}

// machineGate is a workspace whose policy names justin and w1@justin and a
// Todo → In Progress → Verify → Done machine.
func machineGate(t *testing.T) (Gate, kernel.Signer) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	person := kernel.Signer{Agent: "justin", Key: pk}
	w := kernel.Signer{Agent: "w1@justin", Key: wk}
	root := pk.Public().(ed25519.PublicKey)
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root)},
		Agents:  map[string]kernel.Delegation{"w1@justin": {Key: sshsig.AuthorizedKey(wk.Public().(ed25519.PublicKey)), Roles: []string{kernel.RolePlanner, kernel.RoleWorker}}},
		Members: map[string]kernel.Member{"ana": {Name: "Ana"}},
		Statuses: []kernel.StatusDef{
			{Name: "Todo", Stage: kernel.StageOpen, On: map[string]kernel.Transition{"CLAIM": {Target: "In Progress"}}},
			{Name: "In Progress", Stage: kernel.StageActive, On: map[string]kernel.Transition{"HANDOFF": {Target: "Verify"}}},
			{Name: "Verify", Stage: kernel.StageActive},
			{Name: "Done", Stage: kernel.StageDone},
		}}
	if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	g := Gate{Repo: r, Auth: pol, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	return g, w
}

// A status written as a raw event, alone or in a batch, meets the same
// refusals SetStatus gives: the machine's exits, and Done only through
// verify. A batch judges each move from the one before it.
func TestEveryWritePathMeetsTheWorkflow(t *testing.T) {
	g, w := machineGate(t)
	if _, err := g.Append(w, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	status := func(name string) kernel.Event { return kernel.Event{Kind: kernel.KindStatus, Task: "t1", Status: name} }
	if _, err := g.Append(w, status("Verify")); err == nil || !strings.Contains(err.Error(), "CLAIM → In Progress") {
		t.Fatalf("raw append skipped a step: %v", err)
	}
	if _, _, err := g.AppendBatch(w, []kernel.Event{status("Verify")}, 100); err == nil || !strings.Contains(err.Error(), "CLAIM → In Progress") {
		t.Fatalf("batch skipped a step: %v", err)
	}
	if _, _, err := g.AppendBatch(w, []kernel.Event{status("Done")}, 100); err == nil || !strings.Contains(err.Error(), "through verify") {
		t.Fatalf("batch marked Done: %v", err)
	}
	if _, _, err := g.AppendBatch(w, []kernel.Event{status("in progress"), status("Verify")}, 100); err != nil {
		t.Fatalf("a batch of two legal steps: %v", err)
	}
	st, _ := g.Read()
	if got := st.Tasks["t1"].Status; got != "Verify" {
		t.Fatalf("status %q, want Verify", got)
	}
	if len(st.Orphans) != 0 {
		t.Fatalf("orphans %v", st.Orphans)
	}
}

// Under a policy, an assignee names a person, a member (no key needed) or
// an agent in it and a delegate names an agent, on every write path; the refusal says who is missing.
func TestAnAssigneeIsSomeoneInThePolicy(t *testing.T) {
	g, w := machineGate(t)
	if _, err := g.Append(w, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	set := func(f, v string) kernel.Event {
		return kernel.Event{Kind: kernel.KindFields, Task: "t1", Set: map[string]string{f: v}, TakeOver: true}
	}
	for _, bad := range []kernel.Event{set("assignee", "nobody"), set("delegate", "justin"), set("delegate", "ana"), set("delegate", "w9@justin")} {
		if _, err := g.Append(w, bad); err == nil || !strings.Contains(err.Error(), "policy") {
			t.Errorf("append %v: %v", bad.Set, err)
		}
		if _, _, err := g.AppendBatch(w, []kernel.Event{bad}, 100); err == nil || !strings.Contains(err.Error(), "policy") {
			t.Errorf("batch %v: %v", bad.Set, err)
		}
	}
	for _, ok := range []kernel.Event{set("assignee", "justin"), set("assignee", "ana"), set("assignee", "w1@justin"), set("delegate", "w1@justin"), set("assignee", "")} {
		if _, err := g.Append(w, ok); err != nil {
			t.Errorf("%v: %v", ok.Set, err)
		}
	}
}
