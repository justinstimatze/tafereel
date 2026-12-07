package mcpserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// Over MCP a contested done-when blocks verify, whose refusal names
// tafereel_resolve; only the policy's judge is offered the tool, a call
// from anyone else is refused naming the role, and once the judge
// resolves the contest verify passes.
func TestAJudgeResolvesAContestOverMCPAndOnlyAJudgeIsOfferedIt(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	signerOf := func(name string) kernel.Signer {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		return kernel.Signer{Agent: name, Key: k}
	}
	person, w, v, j := signerOf("casey"), signerOf("w1@casey"), signerOf("v1@casey"), signerOf("j1@casey")
	key := func(s kernel.Signer) string { return sshsig.AuthorizedKey(s.Key.Public().(ed25519.PublicKey)) }
	root := person.Key.Public().(ed25519.PublicKey)
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"casey": key(person)},
		Agents: map[string]kernel.Delegation{
			w.Agent: {Key: key(w), Roles: []string{kernel.RolePlanner, kernel.RoleWorker}},
			v.Agent: {Key: key(v), Roles: []string{kernel.RoleVerifier}},
			j.Agent: {Key: key(j), Roles: []string{kernel.RoleJudge}},
		}}
	if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	filed, err := r.Append(w, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{
		"spec": "do t1", "done-when": "- [ ] t1 works"}}, 20)
	if err != nil {
		t.Fatal(err)
	}
	ticked, err := r.Append(w, 0, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: "t1", Section: "done-when", Base: filed, Text: "- [x] t1 works · fact:checked by hand"}, 21)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Append(w, 0, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: "t1", Section: "done-when", Base: filed, Text: "- [ ] t1 works, and more"}, 22); err != nil {
		t.Fatal(err)
	}
	if err := r.MakeReady(pol, w, "t1", "", 0, 30); err != nil {
		t.Fatal(err)
	}
	servers := map[string]*Server{}
	serve := func(s kernel.Signer) *mcp.ClientSession {
		srv, err := New(Config{Repo: r, Signer: s, Now: func() int64 { return 1000 },
			Auth: func() (kernel.Auth, error) { return pol, nil }})
		if err != nil {
			t.Fatal(err)
		}
		servers[s.Agent] = srv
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
	ws, vs, js := serve(w), serve(v), serve(j)
	offered := func(cs *mcp.ClientSession) bool {
		call(t, cs, "tafereel_pulse", nil) // the menu follows the first fold
		res, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(res.Tools, func(tl *mcp.Tool) bool { return tl.Name == "tafereel_resolve" })
	}
	if offered(ws) || offered(vs) || !offered(js) {
		t.Fatalf("resolve offered: worker %v, verifier %v, judge %v; want only the judge", offered(ws), offered(vs), offered(js))
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"tafereel_claim", map[string]any{"task": "t1"}},
		{"tafereel_release", map[string]any{"handoff": "ticked; the second patch is contested"}},
	} {
		if res := call(t, ws, c.tool, c.args); res.IsError {
			t.Fatalf("%s: %s", c.tool, body(res))
		}
	}
	call(t, vs, "tafereel_brief", map[string]any{"task": "t1"})
	if res := call(t, vs, "tafereel_verify", map[string]any{"task": "t1"}); !res.IsError || !strings.Contains(body(res), "tafereel_resolve") {
		t.Fatalf("verify while contested: %s", body(res))
	}
	wsrv := servers[w.Agent]
	wsrv.mu.Lock()
	_, _, err = wsrv.resolve(resolveIn{Task: "t1", Section: "done-when", Winner: ticked})
	wsrv.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "judge") {
		t.Fatalf("a worker's resolve: %v", err)
	}
	if res := call(t, js, "tafereel_resolve", map[string]any{"task": "t1", "section": "done-when", "winner": ticked}); res.IsError {
		t.Fatalf("the judge's resolve: %s", body(res))
	}
	call(t, vs, "tafereel_diff", map[string]any{"task": "t1"})
	if res := call(t, vs, "tafereel_verify", map[string]any{"task": "t1"}); res.IsError {
		t.Fatalf("verify after the resolve: %s", body(res))
	}
}
