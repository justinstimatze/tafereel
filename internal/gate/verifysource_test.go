package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// The import rewriting a task's source section between a verifier's read and
// its verify does not refuse the verify; another writer's change to the
// done-when still does.
func TestAnImportedSourceChangeDoesNotMakeAVerifyStale(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, kw, _ := ed25519.GenerateKey(rand.Reader)
	_, ki, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w@casey", Key: kw}
	imp := kernel.Signer{Agent: "linear@casey", Key: ki}
	keys := kernel.Keys{w.Agent: kw.Public().(ed25519.PublicKey), imp.Agent: ki.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	gateFor := func(agent string) Gate {
		store, err := view.OpenStore(dir, agent)
		if err != nil {
			t.Fatal(err)
		}
		return Gate{Repo: r, Auth: keys, Store: store, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	}
	g, gi := gateFor(w.Agent), gateFor(imp.Agent)
	current := func(task, section string) string {
		st, err := g.Read()
		if err != nil {
			t.Fatal(err)
		}
		return st.Tasks[task].Sections[section].Current.ID
	}
	for _, task := range []string{"t1", "t2"} {
		if _, err := gi.Append(imp, kernel.Event{V: 1, Kind: kernel.KindFile, Task: task, Sections: map[string]string{
			"spec": "s", "done-when": "- [x] it works · fact:seen", "source": "state Todo"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := g.Missed(task); err != nil { // the verifier reads it
			t.Fatal(err)
		}
	}
	if _, err := gi.Append(imp, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: "t1", Section: "source", Base: current("t1", "source"), Text: "state Verify"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Verify(w, "t1", 200, false); err != nil {
		t.Fatalf("verify after only the source moved: %v", err)
	}
	if _, err := gi.Append(imp, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: "t2", Section: "done-when", Base: current("t2", "done-when"), Text: "- [x] it works · fact:seen\n- [ ] and it ships"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Verify(w, "t2", 201, false); err == nil || !strings.Contains(err.Error(), "moved since your last read") {
		t.Fatalf("verify after the done-when moved: %v", err)
	}
}

// Only the writer of a source section's first version, the import, patches
// it; an agent's patch is refused with the reason and the section to use,
// and the import's own next patch still lands.
func TestOnlyTheImporterPatchesASourceSection(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, kw, _ := ed25519.GenerateKey(rand.Reader)
	_, ki, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w@casey", Key: kw}
	imp := kernel.Signer{Agent: "linear@casey", Key: ki}
	keys := kernel.Keys{w.Agent: kw.Public().(ed25519.PublicKey), imp.Agent: ki.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	gateFor := func(agent string) Gate {
		store, err := view.OpenStore(dir, agent)
		if err != nil {
			t.Fatal(err)
		}
		return Gate{Repo: r, Auth: keys, Store: store, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	}
	g, gi := gateFor(w.Agent), gateFor(imp.Agent)
	source := func() string {
		st, err := g.Read()
		if err != nil {
			t.Fatal(err)
		}
		return st.Tasks["t1"].Sections["source"].Current.ID
	}
	if _, err := gi.Append(imp, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{
		"spec": "s", "done-when": "- [ ] it works", "source": "linear ENG-1\nhash sha256:aa"}}); err != nil {
		t.Fatal(err)
	}
	_, err := g.Append(w, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: "t1", Section: "source", Base: source(), Text: "my notes"})
	if !errors.Is(err, ErrMirrorSection) || !strings.Contains(err.Error(), "only linear@casey") || !strings.Contains(err.Error(), "notes") {
		t.Fatalf("an agent's patch to source: %v", err)
	}
	if _, err := gi.Append(imp, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: "t1", Section: "source", Base: source(), Text: "linear ENG-1\nhash sha256:bb"}); err != nil {
		t.Fatalf("the import's own patch to source: %v", err)
	}
	if _, err := g.Append(w, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: "t1", Section: "notes", Text: "my notes"}); err != nil {
		t.Fatalf("the agent's notes elsewhere: %v", err)
	}
}

// A verifier that never read the task is told so, not that the task moved
// since a read it never made; the refusal counts as its read, so the next
// verify passes.
func TestAVerifyWithNoReadSaysSoAndCountsAsTheRead(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, kw, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w@casey", Key: kw}
	keys := kernel.Keys{w.Agent: kw.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	g := Gate{Repo: r, Auth: keys, Store: store, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	if _, err := r.Append(w, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{
		"spec": "s", "done-when": "- [x] it works · fact:seen"}}, 100); err != nil {
		t.Fatal(err)
	}
	_, err = g.Verify(w, "t1", 200, false)
	if err == nil || !strings.Contains(err.Error(), "you have not read t1") || strings.Contains(err.Error(), "moved since") {
		t.Fatalf("a verify with no read: %v", err)
	}
	if _, err := g.Verify(w, "t1", 201, false); err != nil {
		t.Fatalf("the verify after the refusal showed the task: %v", err)
	}
}
