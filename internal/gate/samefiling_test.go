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

// Two agents on two clones file the same task id, the second before its
// clone has synced the first: the second is refused naming the first filer,
// before its text is written, so nothing is left as an orphan. The winner's
// retry of its own filing passes.
func TestASameIdFilingFromAnotherCloneIsRefusedNamingTheWinner(t *testing.T) {
	ga, gb, a, b := twoClones(t)
	ra := ga.Repo
	rb := gb.Repo
	spec := func(text string) kernel.Event {
		return kernel.Event{V: 1, Kind: kernel.KindFile, Task: "login-audit", Sections: map[string]string{"spec": text, "done-when": "- [ ] it works"}}
	}
	if _, err := ga.Append(a, spec("Audit every sign-in from a")); err != nil {
		t.Fatal(err)
	}
	_, err := gb.Append(b, spec("Log sign-ins from b"))
	var refused *kernel.Refusal
	if !errors.As(err, &refused) || !errors.Is(err, kernel.ErrBadFiling) || !strings.Contains(err.Error(), "already filed by a@justin") {
		t.Fatalf("b's same-id filing: %v", err)
	}
	if err := ra.ReserveTask(a, "login-audit", 30, ga.Auth); err != nil {
		t.Fatalf("the winner's retry was refused: %v", err)
	}
	if _, err := ra.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := rb.Sync(); err != nil {
		t.Fatal(err)
	}
	st, err := gb.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Orphans) != 0 {
		t.Fatalf("a filing was left as an orphan: %+v", st.Orphans)
	}
	if got := st.Tasks["login-audit"].Sections["spec"].Current.Text; got != "Audit every sign-in from a" {
		t.Fatalf("spec %q", got)
	}
}

// twoClones is an origin and two clones of it, a@justin working on the first
// and b@justin on the second, both planners and workers under one policy.
func twoClones(t *testing.T) (ga, gb Gate, a, b kernel.Signer) {
	t.Helper()
	root := t.TempDir()
	origin := root + "/origin.git"
	var dirs []string
	if out, err := exec.Command("git", "init", "-q", "--bare", origin).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, c := range []string{"/a.git", "/b.git"} {
		if out, err := exec.Command("git", "init", "-q", "--bare", root+c).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		if out, err := exec.Command("git", "-C", root+c, "remote", "add", "origin", origin).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		dirs = append(dirs, root+c)
	}
	ra, rb := kernel.OpenRepo(dirs[0]), kernel.OpenRepo(dirs[1])
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	rootKey := []ed25519.PublicKey{pk.Public().(ed25519.PublicKey)}
	signers := map[string]kernel.Signer{}
	agents := map[string]kernel.Delegation{}
	for _, name := range []string{"a@justin", "b@justin"} {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		signers[name] = kernel.Signer{Agent: name, Key: k}
		agents[name] = kernel.Delegation{Key: sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)), Roles: []string{kernel.RolePlanner, kernel.RoleWorker}}
	}
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(rootKey[0])}, Agents: agents}
	if _, err := ra.WritePolicy(kernel.Signer{Agent: "justin", Key: pk}, doc, rootKey, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := rb.Sync(); err != nil {
		t.Fatal(err)
	}
	gate := func(r kernel.Repo) Gate {
		pol, err := r.LoadPolicy(rootKey)
		if err != nil {
			t.Fatal(err)
		}
		rd := kernel.NewReader(r, pol)
		return Gate{Repo: r, Auth: pol, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	}
	return gate(ra), gate(rb), signers["a@justin"], signers["b@justin"]
}
