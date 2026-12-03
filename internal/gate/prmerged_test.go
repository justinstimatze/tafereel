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

// Verify refuses a done-when that cites an unmerged pull request, naming it,
// and passes once it is merged. A pull request whose state cannot be read
// passes, and the note says the check was unavailable. The citation may sit
// in a later segment with prose after it.
func TestVerifyRefusesADoneWhenCitingAnUnmergedPullRequest(t *testing.T) {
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
	merged := map[string]bool{"12": false, "13": true}
	g := Gate{Repo: r, Auth: keys, Store: store, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err },
		PRMerged: func(ref string) (bool, error) {
			m, ok := merged[ref]
			if !ok {
				return false, errors.New("cannot read it")
			}
			return m, nil
		}}
	for task, dw := range map[string]string{
		"t1": "- [x] it works · walked by hand · pr:12 (the guest page)\n- [x] it ships · pr:13",
		"t2": "- [x] it works · pr:99",
	} {
		if _, err := g.Append(w, kernel.Event{V: 1, Kind: kernel.KindFile, Task: task, Sections: map[string]string{"spec": "s", "done-when": dw}}); err != nil {
			t.Fatal(err)
		}
		if _, err := g.Missed(task); err != nil {
			t.Fatal(err)
		}
	}
	_, err = g.Verify(w, "t1", 200, false)
	if err == nil || !strings.Contains(err.Error(), "pull request 12, not merged") || strings.Contains(err.Error(), "13") {
		t.Fatalf("t1 citing an unmerged pull request: %v", err)
	}
	merged["12"] = true
	if note, err := g.Verify(w, "t1", 201, false); err != nil || note != "" {
		t.Fatalf("t1 refused once merged: %v %q", err, note)
	}
	if note, err := g.Verify(w, "t2", 202, false); err != nil || !strings.Contains(note, "unavailable for pull request 99") {
		t.Fatalf("t2 whose pull request cannot be read: %v, note %q", err, note)
	}
}
