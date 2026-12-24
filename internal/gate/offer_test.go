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
	"github.com/justinstimatze/tafereel/internal/view"
)

// A task whose only verdict stops counting (here, its verifier's role is
// taken away under independent verification) is off every queue. It is
// named in the pulse of a verifier who never held it, and next hands it to
// that verifier as a verify, taking no lease, but never to the verifier that
// built it. Once verified again it is offered to nobody.
func TestATaskWhoseVerdictStopsCountingIsOfferedToAVerifierWhoNeverHeldIt(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	_, vk, _ := ed25519.GenerateKey(rand.Reader)
	_, xk, _ := ed25519.GenerateKey(rand.Reader)
	person := kernel.Signer{Agent: "casey", Key: pk}
	w := kernel.Signer{Agent: "w1@casey", Key: wk}
	v := kernel.Signer{Agent: "v2@casey", Key: vk}
	x := kernel.Signer{Agent: "x3@casey", Key: xk}
	root := pk.Public().(ed25519.PublicKey)
	pub := func(k ed25519.PrivateKey) string { return sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)) }
	doc := kernel.PolicyDoc{V: 1, IndependentVerify: true, People: map[string]string{"casey": sshsig.AuthorizedKey(root)},
		Agents: map[string]kernel.Delegation{
			w.Agent: {Key: pub(wk), Roles: []string{kernel.RolePlanner, kernel.RoleWorker, kernel.RoleVerifier}},
			v.Agent: {Key: pub(vk), Roles: []string{kernel.RoleWorker, kernel.RoleVerifier}},
			x.Agent: {Key: pub(xk), Roles: []string{kernel.RoleWorker, kernel.RoleVerifier}},
		}}
	policy := func(at int64) Gate {
		t.Helper()
		if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, at); err != nil {
			t.Fatal(err)
		}
		pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
		if err != nil {
			t.Fatal(err)
		}
		rd := kernel.NewReader(r, pol)
		return Gate{Repo: r, Auth: pol, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	}
	g := policy(10)
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	clock := int64(1000)
	g.Now = func() int64 { clock++; return clock }
	verify := func(g Gate, s kernel.Signer) error {
		t.Helper()
		st, err := view.OpenStore(dir, s.Agent)
		if err != nil {
			t.Fatal(err)
		}
		g.Store = st
		if _, err := g.Missed("t1"); err != nil {
			t.Fatal(err)
		}
		_, err = g.Verify(s, "t1", clock+1, false)
		return err
	}
	// t2 is ticked but was never verified: a planner's to queue, not a check.
	must(g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "t2", Sections: map[string]string{"spec": "s2", "done-when": "- [x] it works · fact:seen"}}))
	must(g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [x] it works · fact:seen"}}))
	must(nil, g.Ready(w, "t1", "", 1, clock))
	must(g.Claim(w, "t1", 600, clock))
	must(nil, g.Release(w, "t1", "built and ticked", clock+5))
	clock += 10
	must(nil, verify(g, v))

	offers := func(g Gate, agent string) []string {
		t.Helper()
		st, err := g.Read()
		if err != nil {
			t.Fatal(err)
		}
		ids, err := r.VerifyOffers(agent, st, g.Auth, clock)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	if got := offers(g, v.Agent); len(got) != 0 {
		t.Fatalf("a counting verdict was offered: %v", got)
	}

	doc.Agents[v.Agent] = kernel.Delegation{Key: pub(vk), Roles: []string{kernel.RoleWorker}}
	g = policy(20)
	g.Now = func() int64 { clock++; return clock }
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks["t1"].Done != nil || st.Tasks["t1"].NotDone == "" {
		t.Fatalf("a verdict by an agent that lost the verifier role still counts: %+v", st.Tasks["t1"])
	}

	// The pulse: the "for you" block a verifier's pulse appends.
	store, err := view.OpenStore(dir, x.Agent)
	if err != nil {
		t.Fatal(err)
	}
	text, err := store.InboxFor(st, x.Agent, "", clock, view.VerifyItems(st, offers(g, x.Agent))...)
	if err != nil || !strings.Contains(text, "s (t1) waits for a verifier who never held it") {
		t.Fatalf("the verifier's pulse does not name the task: %q %v", text, err)
	}
	if got := offers(g, x.Agent); len(got) != 1 {
		t.Fatalf("offers to a verifier who never held them: %v, want only t1", got)
	}
	if got := offers(g, w.Agent); len(got) != 0 {
		t.Fatalf("the builder is offered its own work: %v", got)
	}
	if got := offers(g, v.Agent); len(got) != 0 {
		t.Fatalf("an agent without the verifier role is offered a check: %v", got)
	}

	// next: the builder is passed over, the other verifier gets a verify.
	if l, err := g.Next(w, kernel.Pick{}, 600, clock); !errors.Is(err, kernel.ErrNotReady) {
		t.Fatalf("next handed the builder its own work: %+v %v", l, err)
	}
	l, err := g.Next(x, kernel.Pick{}, 600, clock)
	if err != nil || l.Task != "t1" || l.State != kernel.StateToVerify {
		t.Fatalf("next to a verifier who never held it: %+v %v", l, err)
	}
	if n := VerifyNote(l, func(s string) string { return "tafereel_" + s }); !strings.Contains(n, "no lease taken") {
		t.Fatalf("the offer's note: %q", n)
	}
	// t2, queued with its done-when ticked, is offered the same way and never
	// had a verdict: its note claims none.
	must(nil, g.Ready(w, "t2", "", 1, clock))
	must(nil, verify(g, x))
	l2, err := g.Next(x, kernel.Pick{}, 600, clock)
	if err != nil || l2.Task != "t2" || l2.State != kernel.StateToVerify {
		t.Fatalf("next on a ticked task nobody verified: %+v %v", l2, err)
	}
	if n := VerifyNote(l2, func(s string) string { return "tafereel_" + s }); !strings.Contains(n, "t2 waits to be checked") || strings.Contains(n, "verdict") {
		t.Fatalf("the note on a task that never had a verdict: %q", n)
	}
	if lease, err := r.LeaseOf("t1", g.Auth); err != nil || lease != nil && lease.State == "claimed" {
		t.Fatalf("the offer took a lease: %+v %v", lease, err)
	}

	if st, err = g.Read(); err != nil || st.Tasks["t1"].Done == nil {
		t.Fatalf("the independent verdict did not count: %v", err)
	}
	if got := offers(g, x.Agent); len(got) != 0 {
		t.Fatalf("a task verified again is still offered: %v", got)
	}
}
