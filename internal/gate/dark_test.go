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

// A task in the Dark status (merged behind a flag that is still off) is not
// Done: verify refuses it until evidence carrying a ref (the run showing the
// flag on, or the commit turning it on) is recorded after it went dark.
// Evidence from before it went dark, or with no ref, does not lift it, and
// a task that is not dark is untouched.
func TestADarkTaskIsNotDoneUntilEvidenceShowsTheFlagOn(t *testing.T) {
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
		Agents: map[string]kernel.Delegation{w.Agent: {Key: sshsig.AuthorizedKey(wk.Public().(ed25519.PublicKey)),
			Roles: []string{kernel.RolePlanner, kernel.RoleWorker, kernel.RoleVerifier}}},
		Statuses: []kernel.StatusDef{
			{Name: "Todo", Stage: kernel.StageOpen},
			{Name: "In Progress", Stage: kernel.StageActive},
			{Name: "Dark", Stage: kernel.StageActive},
			{Name: "Done", Stage: kernel.StageDone},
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
	clock := time.Now().Unix()
	g := Gate{Repo: r, Auth: pol, Store: store, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err },
		Now: func() int64 { clock++; return clock }}
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cite := func(task, ref string) {
		t.Helper()
		must(g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: task, Text: "checked", Ref: ref}))
	}
	verify := func(task string) error {
		t.Helper()
		if _, err := g.Missed(task); err != nil {
			t.Fatal(err)
		}
		_, err := g.Verify(w, task, clock+1, false)
		return err
	}
	for _, task := range []string{"t1", "t2", "t3"} {
		must(g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: task, Sections: map[string]string{"spec": "s", "done-when": "- [x] it works · fact:seen"}}))
		must(nil, g.Ready(w, task, "", 1, clock))
		must(r.Claim(w, task, 3600, time.Now().Unix(), pol))
		cite(task, "run:before")
	}
	must(g.SetStatus(w, "t1", "Dark", "", 0))
	must(g.SetStatus(w, "t2", "Dark", "", 0))
	if err := verify("t1"); err == nil || !strings.Contains(err.Error(), "task is Dark") {
		t.Fatalf("t1 dark with only evidence from before: %v", err)
	}
	must(g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "t2", Text: "flag is on, trust me"}))
	if err := verify("t2"); err == nil || !strings.Contains(err.Error(), "task is Dark") {
		t.Fatalf("t2 dark with fresh evidence carrying no ref: %v", err)
	}
	cite("t1", "run:flag-on-in-prod")
	if err := verify("t1"); err != nil {
		t.Fatalf("t1 refused after a run showed the flag on: %v", err)
	}
	if err := verify("t3"); err != nil {
		t.Fatalf("t3, never dark, refused: %v", err)
	}
}
