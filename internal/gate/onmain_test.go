package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// Done waits until every commit cited as evidence is on the code
// checkout's default branch, refusing in the same breath as every other
// reason, and passes once the commit is merged.
func TestDoneWaitsUntilEveryCitedCommitIsOnMain(t *testing.T) {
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
	git("checkout", "-q", "-b", "side")
	git("commit", "-q", "--allow-empty", "-m", "work")
	work := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")

	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w1@justin", Key: k}
	keys := kernel.Keys{w.Agent: k.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	g := Gate{Repo: r, Auth: keys, Store: store, CodeRoot: code, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	for task, dw := range map[string]string{"t1": "- [x] it works · fact:seen", "t2": "- [ ] it works"} {
		if _, err := g.Append(w, kernel.Event{V: 1, Kind: kernel.KindFile, Task: task, Sections: map[string]string{"spec": "s", "done-when": dw}}); err != nil {
			t.Fatal(err)
		}
		if _, err := g.Append(w, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: task, Text: "built", Ref: "commit:" + work}); err != nil {
			t.Fatal(err)
		}
		if _, err := g.Missed(task); err != nil {
			t.Fatal(err)
		}
	}
	_, err = g.Verify(w, "t2", 200, false)
	if err == nil || !strings.Contains(err.Error(), work) || !strings.Contains(err.Error(), "not on main") || !strings.Contains(err.Error(), "not ticked") {
		t.Fatalf("t2 with an unmerged commit and an unchecked item: %v", err)
	}
	if _, err := g.Verify(w, "t1", 200, false); err == nil || !strings.Contains(err.Error(), "not on main") {
		t.Fatalf("t1 passed with its commit off main: %v", err)
	}
	git("merge", "-q", "--ff-only", "side")
	if note, err := g.Verify(w, "t1", 201, false); err != nil || note != "" {
		t.Fatalf("t1 refused with its commit on main: %v %q", err, note)
	}

	// With no code checkout the check cannot run: Done passes, and says so.
	g.CodeRoot = ""
	if _, err := g.Append(w, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t3", Sections: map[string]string{"spec": "s", "done-when": "- [x] it works · fact:seen"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(w, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: "t3", Text: "built", Ref: "commit:" + work}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Missed("t3"); err != nil {
		t.Fatal(err)
	}
	if note, err := g.Verify(w, "t3", 202, false); err != nil || !strings.Contains(note, "unavailable") {
		t.Fatalf("t3 with no checkout: %v, note %q", err, note)
	}
}

// A commit cited only in a done-when line, with no evidence entry for it,
// holds Done back too until it is on main.
func TestDoneWaitsForACommitCitedOnlyInTheDoneWhen(t *testing.T) {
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
	git("checkout", "-q", "-b", "side")
	git("commit", "-q", "--allow-empty", "-m", "work")
	work := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w1@justin", Key: k}
	keys := kernel.Keys{w.Agent: k.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	g := Gate{Repo: r, Auth: keys, Store: store, CodeRoot: code, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	if _, err := g.Append(w, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [x] it works · commit:" + work}}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Missed("t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Verify(w, "t1", 200, false); err == nil || !strings.Contains(err.Error(), work) || !strings.Contains(err.Error(), "not on main") {
		t.Fatalf("a done-when commit off main: %v", err)
	}
	git("merge", "-q", "--ff-only", "side")
	if _, err := g.Verify(w, "t1", 201, false); err != nil {
		t.Fatalf("refused with its commit on main: %v", err)
	}
}
