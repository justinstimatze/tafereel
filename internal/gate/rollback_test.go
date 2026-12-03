package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// A sync that kept refs the remote lost still reached the remote, so a
// verify goes ahead; a sync that could not reach it still refuses one.
func TestARefTheRemoteRolledBackDoesNotStopVerifyingAnotherTask(t *testing.T) {
	root := t.TempDir()
	origin, dir := root+"/origin.git", root+"/c.git"
	for _, args := range [][]string{{"init", "-q", "--bare", origin}, {"init", "-q", "--bare", dir}, {"-C", dir, "remote", "add", "origin", origin}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	_, kw, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w@justin", Key: kw}
	keys := kernel.Keys{w.Agent: kw.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	if r.LocalOnly() {
		t.Fatal("the clone opened local-only; verify would not sync")
	}
	rd := kernel.NewReader(r, keys)
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	var syncErr error
	g := Gate{Repo: r, Auth: keys, Store: store, Sync: func() error { return syncErr },
		Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	for _, task := range []string{"t1", "t2"} {
		if _, err := g.Append(w, kernel.Event{V: 1, Kind: kernel.KindFile, Task: task, Sections: map[string]string{
			"spec": "s", "done-when": "- [x] it works · fact:seen"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := g.Missed(task); err != nil {
			t.Fatal(err)
		}
	}
	syncErr = fmt.Errorf("%w: refs/tafereel/claims/other", kernel.ErrRolledBack)
	if _, err := g.Verify(w, "t1", 200, false); err != nil {
		t.Fatalf("verify while another task's claim is kept from a rollback: %v", err)
	}
	syncErr = errors.New("remote origin unreachable")
	if _, err := g.Verify(w, "t2", 201, false); err == nil || !strings.Contains(err.Error(), "could not check the remote") {
		t.Fatalf("verify with the remote unreachable: %v", err)
	}
}
