package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// A person's agent limited to one objective answers that objective's asks;
// the gate refuses its answer to another objective's ask, and the fold drops
// one written past the gate, so no reader counts it. It cannot file under
// another objective, nor write one.
func TestAnAgentLimitedToObjectivesActsOnlyOnThoseObjectivesTasks(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	_, mk, _ := ed25519.GenerateKey(rand.Reader)
	root := pk.Public().(ed25519.PublicKey)
	pub := func(k ed25519.PrivateKey) string { return sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)) }
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root)},
		Agents: map[string]kernel.Delegation{
			"w1@justin":    {Key: pub(wk), Roles: []string{kernel.RolePlanner, kernel.RoleWorker}},
			"coord@justin": {Key: pub(mk), Personal: true, Objectives: []string{"pai"}},
		}}
	if _, err := r.WritePolicy(kernel.Signer{Agent: "justin", Key: pk}, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	clock := int64(1000)
	g := Gate{Repo: r, Auth: pol, Now: func() int64 { clock++; return clock }, // apart, so an answer never ties its ask
		Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	w, coord := kernel.Signer{Agent: "w1@justin", Key: wk}, kernel.Signer{Agent: "coord@justin", Key: mk}
	for _, o := range []string{"pai", "lexicon"} {
		if _, err := r.WriteObjective(kernel.Signer{Agent: "justin", Key: pk}, o, kernel.Objective{V: 1, Title: o}, pol, 20); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.WriteObjective(coord, "lexicon", kernel.Objective{V: 1, Title: "mine now"}, pol, 30); err == nil || !strings.Contains(err.Error(), "out of scope") {
		t.Fatalf("a scoped agent rewrote another objective: %v", err)
	}
	if _, err := r.WriteObjective(coord, "pai", kernel.Objective{V: 1, Title: "pai, sharper"}, pol, 30); err != nil {
		t.Fatalf("a scoped agent could not write its own objective: %v", err)
	}
	must := func(_ Written, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for task, obj := range map[string]string{"t1": "pai", "t2": "lexicon"} {
		must(g.Append(w, file(task, obj)))
		must(g.Append(w, kernel.Event{Kind: kernel.KindAsk, Task: task, Text: "which one?", To: "justin"}))
	}

	must(g.Append(coord, kernel.Event{Kind: kernel.KindAnswer, Task: "t1", Answers: "Q1", Text: "the first"}))
	_, err = g.Append(coord, kernel.Event{Kind: kernel.KindAnswer, Task: "t2", Answers: "Q1", Text: "the first"})
	if !errors.Is(err, kernel.ErrRole) || !strings.Contains(err.Error(), "acts only on pai, and this touches lexicon") {
		t.Fatalf("an answer outside the agent's objectives: %v", err)
	}
	if _, err := g.Append(coord, file("t3", "lexicon")); err == nil || !strings.Contains(err.Error(), "out of scope") {
		t.Fatalf("a filing under another objective: %v", err)
	}
	if _, err := g.Append(coord, file("t4", "")); err == nil || !strings.Contains(err.Error(), "touches no objective") {
		t.Fatalf("a filing under no objective: %v", err)
	}

	// Past the gate: the fold still does not count it.
	if _, err := r.Append(coord, 0, kernel.Event{V: 1, Kind: kernel.KindAnswer, Task: "t2", Answers: "Q1", Text: "the first"}, 2000); err != nil {
		t.Fatal(err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks["t1"].Questions[0].Answer == nil {
		t.Fatal("the answer in scope did not count")
	}
	if st.Tasks["t2"].Questions[0].Answer != nil {
		t.Fatal("the fold counted an answer outside the agent's objectives")
	}

	// An objective the agent wrote before its scope narrowed stops counting.
	d := doc.Agents["coord@justin"]
	d.Objectives = nil
	doc.Agents["coord@justin"] = d
	if _, err := r.WritePolicy(kernel.Signer{Agent: "justin", Key: pk}, doc, []ed25519.PublicKey{root}, 40); err != nil {
		t.Fatal(err)
	}
	wide, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.WriteObjective(coord, "lexicon", kernel.Objective{V: 1, Title: "mine now"}, wide, 50); err != nil {
		t.Fatal(err)
	}
	d.Objectives = []string{"pai"}
	doc.Agents["coord@justin"] = d
	if _, err := r.WritePolicy(kernel.Signer{Agent: "justin", Key: pk}, doc, []ed25519.PublicKey{root}, 60); err != nil {
		t.Fatal(err)
	}
	narrow, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	if objs, err := r.Objectives(narrow); err != nil || objs["lexicon"].Title != "lexicon" {
		t.Fatalf("an objective written outside the agent's scope still counts: %+v %v", objs["lexicon"], err)
	}
}
