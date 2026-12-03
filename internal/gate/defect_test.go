package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"github.com/justinstimatze/tafereel/internal/view"
)

// A worker may call a done-when line a defective check: an ask naming the
// line. It goes to the task's filer unless the worker names someone, a
// line that is no checklist item is refused before it is written, and
// verify refuses while the question is open, saying which claim and who
// answers, then passes once it is answered.
func TestVerifyWaitsWhileADefectiveCheckIsOpenOnTheTask(t *testing.T) {
	g, p, w, read, must := verifyRig(t)
	clock := func() int64 { return g.Now() }
	must(g.Append(p, kernel.Event{Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "s",
		"done-when": "- [x] it works · fact:seen\n- [x] p99 under 1 ms on the laptop · fact:measured"}}))
	must(nil, g.Ready(p, "t1", "", 1, clock()))
	must(g.Repo.Claim(w, "t1", 3600, time.Now().Unix(), g.Auth))

	for _, n := range []int{3, 9} {
		if _, err := g.Append(w, kernel.Event{Kind: kernel.KindAsk, Task: "t1", Text: "?", Check: n}); err == nil || !strings.Contains(err.Error(), "not a checklist item") {
			t.Fatalf("an ask naming done-when line %d was not refused: %v", n, err)
		}
	}
	must(g.Append(w, kernel.Event{Kind: kernel.KindAsk, Task: "t1", Text: "the laptop is not the target; nothing here can meet it", Check: 2}))
	st, err := read()
	if err != nil {
		t.Fatal(err)
	}
	qs := st.Tasks["t1"].Questions
	if len(qs) != 1 || qs[0].Check != "p99 under 1 ms on the laptop" || qs[0].To != p.Agent {
		t.Fatalf("questions %+v", qs)
	}
	verify := func() error {
		t.Helper()
		if _, err := g.Missed("t1"); err != nil {
			t.Fatal(err)
		}
		_, err := g.Verify(w, "t1", clock(), false)
		return err
	}
	err = verify()
	if err == nil || !strings.Contains(err.Error(), "Q1 by w1@justin calls a done-when check defective (p99 under 1 ms on the laptop); plan@justin answers it") {
		t.Fatalf("verify with a defective check open: %v", err)
	}
	must(g.Append(p, kernel.Event{Kind: kernel.KindAnswer, Task: "t1", Answers: "Q1", Text: "laptop is the target for now; keep it"}))
	if err := verify(); err != nil {
		t.Fatalf("verify once the defective check was answered: %v", err)
	}
}

// verifyRig is a workspace with a planner p and a worker w that may also
// verify (independent verification off), read through a gate whose clock
// ticks a second per call.
func verifyRig(t *testing.T) (Gate, kernel.Signer, kernel.Signer, func() (*kernel.State, error), func(any, error)) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, rk, _ := ed25519.GenerateKey(rand.Reader)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	person := kernel.Signer{Agent: "justin", Key: rk}
	p := kernel.Signer{Agent: "plan@justin", Key: pk}
	w := kernel.Signer{Agent: "w1@justin", Key: wk}
	root := rk.Public().(ed25519.PublicKey)
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root)},
		Agents: map[string]kernel.Delegation{
			p.Agent: {Key: sshsig.AuthorizedKey(pk.Public().(ed25519.PublicKey)), Roles: []string{kernel.RolePlanner}},
			w.Agent: {Key: sshsig.AuthorizedKey(wk.Public().(ed25519.PublicKey)), Roles: []string{kernel.RoleWorker, kernel.RoleVerifier}},
		}}
	if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	read := func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }
	clock := time.Now().Unix()
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	return Gate{Repo: r, Auth: pol, Store: store, Read: read, Now: func() int64 { clock++; return clock }}, p, w, read, must
}

// A ticked line rests on the task as it read when its proof was taken: once
// the spec changes after the newest evidence, verify names each ticked line
// until evidence lands after the change, and passes then.
func TestATickedLineWhoseEvidencePredatesTheLastPatchIsRefusedOnVerify(t *testing.T) {
	g, p, w, read, must := verifyRig(t)
	must(g.Append(p, kernel.Event{Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "cache the export", "done-when": "- [ ] the export is cached\n- [ ] the cache is dropped on write"}}))
	must(nil, g.Ready(p, "t1", "", 1, g.Now()))
	must(g.Repo.Claim(w, "t1", 3600, time.Now().Unix(), g.Auth))
	sec := func(name string) string {
		st, err := read()
		if err != nil {
			t.Fatal(err)
		}
		return st.Tasks["t1"].Sections[name].Current.ID
	}
	must(g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "t1", Text: "ran the suite", Ref: "run:1"}))
	must(g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "done-when", Base: sec("done-when"), Text: "- [x] the export is cached · run:1\n- [x] the cache is dropped on write · run:1"}))
	must(g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "spec", Base: sec("spec"), Text: "cache the export and the brief"}))
	verify := func() error {
		t.Helper()
		if _, err := g.Missed("t1"); err != nil {
			t.Fatal(err)
		}
		_, err := g.Verify(w, "t1", g.Now(), false)
		return err
	}
	err := verify()
	for _, n := range []string{"line 1", "line 2"} {
		if err == nil || !strings.Contains(err.Error(), n+" is ticked on evidence older than the last change to spec") {
			t.Fatalf("verify on proof older than the spec, %s: %v", n, err)
		}
	}
	must(g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "t1", Text: "ran the suite on the new spec", Ref: "run:2"}))
	if err := verify(); err != nil {
		t.Fatalf("verify once evidence followed the change: %v", err)
	}
}
