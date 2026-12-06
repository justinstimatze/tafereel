package mcpserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os/exec"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// When a person changes the policy, the next pulse names who and what,
// for the agent whose roles moved and for a person reading their own
// pulse: neither has to read the policy to learn verify was taken away.
func TestThePulseAfterAPolicyChangeNamesWhoChangedItAndWhat(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	signerOf := func(name string) kernel.Signer {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		return kernel.Signer{Agent: name, Key: k}
	}
	person, w := signerOf("casey"), signerOf("w1@casey")
	key := func(s kernel.Signer) string { return sshsig.AuthorizedKey(s.Key.Public().(ed25519.PublicKey)) }
	roots := []ed25519.PublicKey{person.Key.Public().(ed25519.PublicKey)}
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"casey": key(person)},
		Agents: map[string]kernel.Delegation{w.Agent: {Key: key(w), Roles: []string{kernel.RolePlanner, kernel.RoleWorker, kernel.RoleVerifier}}}}
	if _, err := r.WritePolicy(person, doc, roots, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy(roots)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Append(w, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{
		"spec": "do t1", "done-when": "- [ ] t1 works"}}, 20); err != nil {
		t.Fatal(err)
	}
	if err := r.MakeReady(pol, w, "t1", "", 0, 30); err != nil {
		t.Fatal(err)
	}
	serve := func(s kernel.Signer, personal bool) *mcp.ClientSession {
		srv, err := New(Config{Repo: r, Signer: s, Personal: personal, Now: func() int64 { return 1000 },
			Auth: func() (kernel.Auth, error) { return r.LoadPolicy(roots) }})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		st, ct := mcp.NewInMemoryTransports()
		if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
			t.Fatal(err)
		}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: s.Agent}, nil).Connect(ctx, ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		return cs
	}
	agent, desk := serve(w, false), serve(person, true)
	first := body(call(t, agent, "tafereel_pulse", map[string]any{}))
	body(call(t, desk, "tafereel_pulse", map[string]any{}))
	if strings.Contains(first, "policy changed by") {
		t.Fatalf("a first pulse reports a policy change it never saw happen:\n%s", first)
	}
	doc.Agents = map[string]kernel.Delegation{w.Agent: {Key: key(w), Roles: []string{kernel.RolePlanner, kernel.RoleWorker}}}
	if _, err := r.WritePolicy(person, doc, roots, 40); err != nil {
		t.Fatal(err)
	}
	want := "policy changed by casey: w1@casey roles planner,verifier,worker -> planner,worker"
	if p := body(call(t, agent, "tafereel_pulse", map[string]any{})); !strings.Contains(p, want+" (roles are re-judged on the next read)") {
		t.Errorf("the agent's pulse:\n%s", p)
	}
	if p := body(call(t, desk, "tafereel_pulse", map[string]any{})); !strings.Contains(p, want) {
		t.Errorf("the person's pulse:\n%s", p)
	}
}
