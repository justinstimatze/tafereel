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

// Over MCP a worker drops a done-when check and releases; the verifier's
// brief names the dropped line, verify is refused naming it, and verify
// with accept_rewrite marks it Done.
func TestVerifyOverMCPNeedsAHoldersRewriteAccepted(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	signerOf := func(name string) kernel.Signer {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		return kernel.Signer{Agent: name, Key: k}
	}
	person, w, v := signerOf("justin"), signerOf("w1@justin"), signerOf("v1@justin")
	key := func(s kernel.Signer) string { return sshsig.AuthorizedKey(s.Key.Public().(ed25519.PublicKey)) }
	root := person.Key.Public().(ed25519.PublicKey)
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"justin": key(person)},
		Agents: map[string]kernel.Delegation{
			w.Agent: {Key: key(w), Roles: []string{kernel.RolePlanner, kernel.RoleWorker}},
			v.Agent: {Key: key(v), Roles: []string{kernel.RoleVerifier}},
		}}
	if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	filed, err := r.Append(w, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{
		"spec": "do t1", "done-when": "- [ ] t1 works\n- [ ] a person approves the copy"}}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.MakeReady(pol, w, "t1", "", 0, 30); err != nil {
		t.Fatal(err)
	}
	serve := func(s kernel.Signer) *mcp.ClientSession {
		srv, err := New(Config{Repo: r, Signer: s, Now: func() int64 { return 1000 },
			Auth: func() (kernel.Auth, error) { return pol, nil }})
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
	ws, vs := serve(w), serve(v)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"tafereel_claim", map[string]any{"task": "t1"}},
		{"tafereel_patch", map[string]any{"section": "done-when", "base": filed, "text": "- [x] t1 works · fact:checked by hand"}},
		{"tafereel_release", map[string]any{"handoff": "done; the copy review is not needed"}},
	} {
		if res := call(t, ws, c.tool, c.args); res.IsError {
			t.Fatalf("%s: %s", c.tool, body(res))
		}
	}
	if b := body(call(t, vs, "tafereel_brief", map[string]any{"task": "t1"})); !strings.Contains(b, "- a person approves the copy") || !strings.Contains(b, "accept_rewrite") {
		t.Fatalf("the verifier's brief:\n%s", b)
	}
	if res := call(t, vs, "tafereel_verify", map[string]any{"task": "t1"}); !res.IsError || !strings.Contains(body(res), "a person approves the copy") {
		t.Fatalf("verify without accepting: %s", body(res))
	}
	if res := call(t, vs, "tafereel_verify", map[string]any{"task": "t1", "accept_rewrite": true}); res.IsError {
		t.Fatalf("verify accepting: %s", body(res))
	}
}
