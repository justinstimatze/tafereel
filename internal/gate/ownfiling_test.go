package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os/exec"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// A worker claims a task it filed with a done-when without a planner
// queueing it. A filing without a done-when, another worker's filing, and a
// filing a planner queued and took back out still wait for a planner.
func TestAWorkerClaimsItsOwnFilingWithoutAPlanner(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	person := kernel.Signer{Agent: "justin", Key: pk}
	root := pk.Public().(ed25519.PublicKey)
	signers := map[string]kernel.Signer{}
	agents := map[string]kernel.Delegation{}
	for name, roles := range map[string][]string{"w1@justin": {kernel.RoleWorker}, "w2@justin": {kernel.RoleWorker}, "p@justin": {kernel.RolePlanner}} {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		signers[name] = kernel.Signer{Agent: name, Key: k}
		agents[name] = kernel.Delegation{Key: sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)), Roles: roles}
	}
	if _, err := r.WritePolicy(person, kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root)}, Agents: agents}, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	g := Gate{Repo: r, Auth: pol, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	w1, w2, p := signers["w1@justin"], signers["w2@justin"], signers["p@justin"]
	for _, e := range []kernel.Event{file("mine", ""), file("taken-back", ""), {V: 1, Kind: kernel.KindFile, Task: "nodw", Sections: map[string]string{"spec": "s"}}} {
		if _, err := g.Append(w1, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Ready(p, "taken-back", "", 1, 20); err != nil {
		t.Fatal(err)
	}
	if err := r.UnreadyAll(pol, p, []string{"taken-back"}, 21); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Claim(w2, "mine", 600, 30); !errors.Is(err, kernel.ErrNotReady) {
		t.Fatalf("another worker claimed w1's unqueued filing: %v", err)
	}
	if l, err := g.Claim(w1, "mine", 600, 31); err != nil || l.Holder != w1.Agent {
		t.Fatalf("the filer could not claim its own filing: %+v %v", l, err)
	}
	for _, task := range []string{"nodw", "taken-back"} {
		if _, err := g.Claim(w1, task, 600, 32); !errors.Is(err, kernel.ErrNotReady) {
			t.Errorf("%s: claimed without a planner: %v", task, err)
		}
	}
	if err := r.ReadyOwn(pol, p, "nodw", "", 33); !errors.Is(err, kernel.ErrRole) {
		t.Errorf("a planner that is no worker queued through ReadyOwn: %v", err)
	}
}
