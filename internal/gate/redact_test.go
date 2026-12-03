package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// redactGate is a workspace with a worker and a personal agent, both
// justin's.
func redactGate(t *testing.T) (g Gate, worker, personal kernel.Signer) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	_, mk, _ := ed25519.GenerateKey(rand.Reader)
	root := pk.Public().(ed25519.PublicKey)
	pub := func(k ed25519.PrivateKey) string { return sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)) }
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": sshsig.AuthorizedKey(root)},
		Agents: map[string]kernel.Delegation{
			"w1@justin": {Key: pub(wk), Roles: []string{kernel.RolePlanner, kernel.RoleWorker}},
			"me@justin": {Key: pub(mk), Personal: true},
		}}
	if _, err := r.WritePolicy(kernel.Signer{Agent: "justin", Key: pk}, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	g = Gate{Repo: r, Auth: pol, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	return g, kernel.Signer{Agent: "w1@justin", Key: wk}, kernel.Signer{Agent: "me@justin", Key: mk}
}

// Only a person's own agent may erase text, and a refused redaction says
// every reason at once.
func TestOnlyAPersonsAgentMayRedactAndARefusalGivesEveryReason(t *testing.T) {
	g, w, me := redactGate(t)
	g.Now = func() int64 { return 50 }
	if _, err := g.Append(w, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(w, "t1", "", 0, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Claim(w, "t1", 600, 20); err != nil {
		t.Fatal(err)
	}
	ev, err := g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "t1", Text: "a customer's email"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.Redact(w, strings.Repeat("0", 40), 100)
	if err == nil || !strings.Contains(err.Error(), "only a person's own agent") || !strings.Contains(err.Error(), "no event") {
		t.Fatalf("a worker redacting a missing event: %v", err)
	}
	if _, err := g.Redact(w, ev.ID, 100); err == nil {
		t.Fatal("a worker redacted text")
	}
	st, _ := g.Read()
	if got := st.Tasks["t1"].Evidence[0].Text; got != "a customer's email" {
		t.Fatalf("a refused redaction changed the text: %q", got)
	}
	if _, err := g.Redact(me, ev.ID, 100); err != nil {
		t.Fatal(err)
	}
	st, _ = g.Read()
	if got := st.Tasks["t1"].Evidence[0].Text; got != kernel.RedactedText {
		t.Fatalf("after redaction the evidence reads %q", got)
	}
}
