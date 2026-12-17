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

// An auditor draws a Done task over MCP on the default window and reopens
// it with the reason; the verifier's own draw never holds the task it verified. A
// worker without a role that may reopen is refused, and so is the task's own
// verifier, whose verdict the reopen would revoke.
func TestAnAuditorReopensADoneTaskOverMCP(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	signerOf := func(name string) kernel.Signer {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		return kernel.Signer{Agent: name, Key: k}
	}
	person, w, w2, a := signerOf("casey"), signerOf("w1@casey"), signerOf("w2@casey"), signerOf("audit@casey")
	key := func(s kernel.Signer) string { return sshsig.AuthorizedKey(s.Key.Public().(ed25519.PublicKey)) }
	root := person.Key.Public().(ed25519.PublicKey)
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"casey": key(person)},
		Agents: map[string]kernel.Delegation{
			w.Agent:  {Key: key(w), Roles: []string{kernel.RolePlanner, kernel.RoleWorker, kernel.RoleVerifier}},
			w2.Agent: {Key: key(w2), Roles: []string{kernel.RoleWorker}},
			a.Agent:  {Key: key(a), Roles: []string{kernel.RoleAuditor}},
		}}
	if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Append(w, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{
		"spec": "do t1", "done-when": "- [x] t1 works · fact:checked by hand"}}, 20); err != nil {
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
	ws, w2s, as := serve(w), serve(w2), serve(a)
	if res := call(t, ws, "tafereel_claim", map[string]any{"task": "t1"}); res.IsError {
		t.Fatal(body(res))
	}
	if res := call(t, ws, "tafereel_verify", map[string]any{}); res.IsError {
		t.Fatal(body(res))
	}
	if b := body(call(t, as, "tafereel_audit", map[string]any{})); !strings.Contains(b, "t1 verified by w1@casey") {
		t.Fatalf("the audit, on its default window, did not draw t1:\n%s", b)
	}
	if b := body(call(t, ws, "tafereel_audit", map[string]any{})); strings.Contains(b, "t1") {
		t.Fatalf("the verifier drew the task it verified:\n%s", b)
	}
	for name, cs := range map[string]*mcp.ClientSession{"a worker": w2s, "its own verifier": ws} {
		if res := call(t, cs, "tafereel_reopen", map[string]any{"task": "t1", "text": "fails"}); !res.IsError {
			t.Fatalf("%s reopened t1: %s", name, body(res))
		}
	}
	if res := call(t, as, "tafereel_reopen", map[string]any{"task": "t1", "text": "the docs never landed"}); res.IsError {
		t.Fatalf("the auditor's reopen: %s", body(res))
	}
	if b := body(call(t, as, "tafereel_brief", map[string]any{"task": "t1"})); strings.Contains(b, "done: verified") {
		t.Fatalf("t1 still Done after the reopen:\n%s", b)
	}
}

// Over MCP a planner closes a task, a status move on it is refused naming
// reopen, and tafereel_reopen takes the close back into the status the task
// had; a worker that did not file it may not.
func TestAPlannerReopensAClosedTaskOverMCP(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	signerOf := func(name string) kernel.Signer {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		return kernel.Signer{Agent: name, Key: k}
	}
	person, p, w := signerOf("casey"), signerOf("plan@casey"), signerOf("w1@casey")
	key := func(s kernel.Signer) string { return sshsig.AuthorizedKey(s.Key.Public().(ed25519.PublicKey)) }
	root := person.Key.Public().(ed25519.PublicKey)
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"casey": key(person)},
		Agents: map[string]kernel.Delegation{
			p.Agent: {Key: key(p), Roles: []string{kernel.RolePlanner}},
			w.Agent: {Key: key(w), Roles: []string{kernel.RoleWorker}},
		}}
	if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Append(p, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "do t1", "done-when": "- [ ] t1 works"}}, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Append(p, 0, kernel.Event{V: 1, Kind: kernel.KindStatus, Task: "t1", Status: "Todo"}, 25); err != nil {
		t.Fatal(err)
	}
	clock := int64(1000)
	serve := func(s kernel.Signer) *mcp.ClientSession {
		srv, err := New(Config{Repo: r, Signer: s, Now: func() int64 { clock++; return clock },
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
	ps, ws := serve(p), serve(w)
	if res := call(t, ps, "tafereel_refine", map[string]any{"action": "close", "task": "t1", "outcome": "wontdo", "why": "not needed"}); res.IsError {
		t.Fatal(body(res))
	}
	if res := call(t, ps, "tafereel_status", map[string]any{"task": "t1", "status": "Backlog"}); !res.IsError || !strings.Contains(body(res), "reopen it first") {
		t.Fatalf("a move on a closed task: %s", body(res))
	}
	if res := call(t, ws, "tafereel_reopen", map[string]any{"task": "t1", "text": "wanted"}); !res.IsError {
		t.Fatalf("a worker that did not file t1 took back its close: %s", body(res))
	}
	if res := call(t, ps, "tafereel_reopen", map[string]any{"task": "t1", "text": "needed after all"}); res.IsError {
		t.Fatalf("the planner's reopen: %s", body(res))
	}
	st, _, err := kernel.NewReader(r, pol).Read()
	if err != nil {
		t.Fatal(err)
	}
	if t1 := st.Tasks["t1"]; t1.Closed != nil || t1.Status != "Todo" {
		t.Fatalf("t1 after the reopen: closed=%+v status=%q", t1.Closed, t1.Status)
	}
}
