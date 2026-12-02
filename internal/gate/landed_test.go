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

// A task whose cited commits are all on main and whose done-when lines are
// all ticked moves to Merged without its agent setting it: when the evidence
// is recorded if the commit is already there, or on the next sweep once it
// merges. A task already past Merged, held by another agent, citing no
// commit since its status was set (a reopen), or with a done-when line still
// open, stays where it is, and a workflow with no Merged status moves
// nothing.
func TestATaskMovesToMergedOnceItsCitedCommitIsOnMainAndEveryLineIsTicked(t *testing.T) {
	code := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", code, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "base")
	landed := git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "side")
	git("commit", "-q", "--allow-empty", "-m", "work")
	pending := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")

	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	_, ok, _ := ed25519.GenerateKey(rand.Reader)
	person := kernel.Signer{Agent: "justin", Key: pk}
	w := kernel.Signer{Agent: "w1@justin", Key: wk}
	o := kernel.Signer{Agent: "o1@justin", Key: ok}
	root := pk.Public().(ed25519.PublicKey)
	roles := []string{kernel.RolePlanner, kernel.RoleWorker}
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root)},
		Agents: map[string]kernel.Delegation{
			w.Agent: {Key: sshsig.AuthorizedKey(wk.Public().(ed25519.PublicKey)), Roles: roles},
			o.Agent: {Key: sshsig.AuthorizedKey(ok.Public().(ed25519.PublicKey)), Roles: roles}},
		Statuses: []kernel.StatusDef{
			{Name: "Todo", Stage: kernel.StageOpen},
			{Name: "In Progress", Stage: kernel.StageActive},
			{Name: "Merged", Stage: kernel.StageActive},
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
	clock := time.Now().Unix()
	g := Gate{Repo: r, Auth: pol, CodeRoot: code, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err },
		Now: func() int64 { clock++; return clock }} // one second a write, so order is time
	status := func(task string) string {
		t.Helper()
		st, err := g.Read()
		if err != nil {
			t.Fatal(err)
		}
		return st.Tasks[task].Status
	}
	cite := func(s kernel.Signer, task, sha string) Written {
		t.Helper()
		wr, err := g.Append(s, kernel.Event{Kind: kernel.KindEvidence, Task: task, Text: "built", Ref: "commit:" + sha})
		if err != nil {
			t.Fatal(err)
		}
		return wr
	}
	for task, st := range map[string]string{"t1": "In Progress", "t2": "In Progress", "t3": "Verify", "t4": "In Progress", "t5": "In Progress", "t6": "In Progress", "t7": "In Progress"} {
		ev := file(task, "")
		ev.Sections = map[string]string{"spec": "s", "done-when": "- [x] it works · commit:" + landed}
		if task == "t7" { // t7 ticks its first line and keeps its second open
			ev.Sections["done-when"] += "\n- [ ] it ships"
		}
		if _, err := g.Append(w, ev); err != nil {
			t.Fatal(err)
		}
		if err := g.Ready(w, task, "", 1, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Claim(w, task, 3600, time.Now().Unix(), pol); err != nil {
			t.Fatal(err)
		}
		if _, err := g.SetStatus(w, task, st, "", 100); err != nil {
			t.Fatal(err)
		}
	}

	if wr := cite(w, "t1", landed); status("t1") != "Merged" || !strings.Contains(strings.Join(wr.Notes, " "), "moved to Merged") {
		t.Fatalf("t1 citing a commit on main: status %q, notes %v", status("t1"), wr.Notes)
	}
	cite(w, "t2", pending)
	cite(w, "t3", landed)
	// t7's commit landed but one of its lines is still open: the commit is a
	// step, not the whole task.
	if wr := cite(w, "t7", landed); status("t7") != "In Progress" || len(wr.Notes) != 0 {
		t.Fatalf("t7 with a line open: status %q, notes %v", status("t7"), wr.Notes)
	}
	// t6's merged work failed a check and the task went back to In Progress:
	// its old commit is on main, and it must wait for new work.
	cite(w, "t6", landed)
	if _, err := g.SetStatus(w, "t6", "In Progress", "", 101); err != nil {
		t.Fatal(err)
	}
	if status("t2") != "In Progress" || status("t3") != "Verify" {
		t.Fatalf("moved too early or backwards: t2 %q, t3 %q", status("t2"), status("t3"))
	}
	// t4 passes to another agent, who holds it through the merge.
	if err := r.Release(w, "t4", "over to o1", time.Now().Unix(), pol); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(o, "t4", 3600, time.Now().Unix(), pol); err != nil {
		t.Fatal(err)
	}
	cite(o, "t4", pending)
	held := status("t4")
	git("merge", "-q", "--ff-only", "side")
	moved, skipped, err := g.Landed(w)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(moved, ",") != "t2" || len(skipped) != 1 || !strings.HasPrefix(skipped[0], "t4 ") {
		t.Fatalf("sweep after the merge: moved %v, skipped %v", moved, skipped)
	}
	if status("t2") != "Merged" || status("t3") != "Verify" || status("t4") != held || status("t5") != "In Progress" || status("t6") != "In Progress" || status("t7") != "In Progress" {
		t.Fatalf("after the sweep: t2 %q, t3 %q, t4 %q, t5 (no commit cited) %q, t6 (reopened) %q, t7 (line open) %q", status("t2"), status("t3"), status("t4"), status("t5"), status("t6"), status("t7"))
	}

	// Under Linear's default workflow there is no Merged to move to.
	keys := kernel.Keys{w.Agent: wk.Public().(ed25519.PublicKey)}
	plain := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", plain).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	pr := kernel.OpenRepo(plain)
	prd := kernel.NewReader(pr, keys)
	pg := Gate{Repo: pr, Auth: keys, CodeRoot: code, Read: func() (*kernel.State, error) { st, _, err := prd.Read(); return st, err }}
	if _, err := pg.Append(w, file("p1", "")); err != nil {
		t.Fatal(err)
	}
	if wr, err := pg.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "p1", Text: "built", Ref: "commit:" + landed}); err != nil || len(wr.Notes) != 0 {
		t.Fatalf("default workflow: %v, notes %v", err, wr.Notes)
	}
}
