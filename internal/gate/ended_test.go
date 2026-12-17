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
)

// endedFixture is a workspace with w (planner, worker, verifier), a
// (auditor) and f (a worker that files), and a gate whose clock ticks a
// second at each read of it.
func endedFixture(t *testing.T) (g Gate, w, a, f kernel.Signer, clock *int64) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	signer := func(name string) kernel.Signer {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		return kernel.Signer{Agent: name, Key: k}
	}
	person := signer("casey")
	w, a, f = signer("w1@casey"), signer("audit@casey"), signer("filer@casey")
	key := func(s kernel.Signer) string { return sshsig.AuthorizedKey(s.Key.Public().(ed25519.PublicKey)) }
	root := person.Key.Public().(ed25519.PublicKey)
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"casey": key(person)},
		Agents: map[string]kernel.Delegation{
			w.Agent: {Key: key(w), Roles: []string{kernel.RolePlanner, kernel.RoleWorker, kernel.RoleVerifier}},
			a.Agent: {Key: key(a), Roles: []string{kernel.RoleAuditor}},
			f.Agent: {Key: key(f), Roles: []string{kernel.RoleWorker}},
		}}
	if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	c := time.Now().Unix()
	clock = &c
	g = Gate{Repo: r, Auth: pol, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err },
		Now: func() int64 { *clock++; return *clock }}
	return g, w, a, f, clock
}

// A move on a task that has ended is refused when written, naming the way
// back, where it used to be written and change nothing a reader sees: a
// closed task stays Canceled whatever status is set on it. A Done task is
// refused the same way.
func TestAStatusMoveOnAClosedOrDoneTaskIsRefusedNamingReopen(t *testing.T) {
	g, w, _, _, clock := endedFixture(t)
	for _, task := range []string{"t1", "t2"} {
		if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: task, Sections: map[string]string{"spec": "s " + task, "done-when": "- [x] it works · fact:seen"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Repo.Close(w, "t1", "wontdo", "not needed", g.Auth, *clock); err != nil {
		t.Fatal(err)
	}
	if _, err := g.SetStatus(w, "t1", "Todo", "", *clock); err == nil || !strings.Contains(err.Error(), "closed as wontdo: reopen it first") {
		t.Fatalf("a move on a closed task: %v", err)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindStatus, Task: "t1", Status: "Backlog"}); err == nil || !strings.Contains(err.Error(), "reopen it first") {
		t.Fatalf("a status event on a closed task: %v", err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	if n := kernel.StatusName(kernel.StatusesOf(g.Auth), st.Tasks["t1"], false); n != "Canceled" {
		t.Fatalf("t1 reads %s", n)
	}

	if err := g.Ready(w, "t2", "", 1, *clock); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Repo.Claim(w, "t2", 3600, time.Now().Unix(), g.Auth); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "t2", Text: "checked", Ref: "run:1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Verify(w, "t2", *clock+1, false); err != nil {
		t.Fatal(err)
	}
	if _, err := g.SetStatus(w, "t2", "Todo", "", *clock); err == nil || !strings.Contains(err.Error(), "is Done: reopen it first") {
		t.Fatalf("a move on a Done task: %v", err)
	}
}
