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

// Over MCP a patch that cuts a long section to one line is refused naming
// the sizes and shrink; the same line sent with append lands after the
// section's text; and shrink lets a cut the agent means through.
func TestOverMCPAPatchCannotCutASectionShortUnlessItMeansTo(t *testing.T) {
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
	root := person.Key.Public().(ed25519.PublicKey)
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"casey": key(person)},
		Agents: map[string]kernel.Delegation{w.Agent: {Key: key(w), Roles: []string{kernel.RolePlanner, kernel.RoleWorker}}}}
	if _, err := r.WritePolicy(person, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.TrimSpace(strings.Repeat("a line of a long imported description\n", 12))
	filed, err := r.Append(w, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{
		"spec": long, "done-when": "- [ ] t1 works"}}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.MakeReady(pol, w, "t1", "", 0, 30); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{Repo: r, Signer: w, Now: func() int64 { return 1000 }, Auth: func() (kernel.Auth, error) { return pol, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: w.Agent}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })

	if res := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); res.IsError {
		t.Fatal(body(res))
	}
	res := call(t, cs, "tafereel_patch", map[string]any{"section": "spec", "base": filed, "text": "- one more line"})
	if b := body(res); !res.IsError || !strings.Contains(b, "from 12 lines") || !strings.Contains(b, "append") || !strings.Contains(b, "shrink") {
		t.Fatalf("a patch cutting the spec to one line: %s", b)
	}
	if res := call(t, cs, "tafereel_patch", map[string]any{"section": "spec", "base": filed, "text": "- one more line", "mode": "append"}); res.IsError {
		t.Fatalf("the same line with append: %s", body(res))
	}
	if b := body(call(t, cs, "tafereel_brief", map[string]any{})); !strings.Contains(b, "imported description\n- one more line") {
		t.Fatalf("the brief after append:\n%s", b)
	}
	brief := body(call(t, cs, "tafereel_brief", map[string]any{}))
	i := strings.Index(brief, "## spec (version ")
	base := strings.Fields(brief[i+len("## spec (version "):])[0]
	if res := call(t, cs, "tafereel_patch", map[string]any{"section": "spec", "base": base, "text": "rewritten short", "mode": "shrink"}); res.IsError {
		t.Fatalf("a cut the agent means: %s", body(res))
	}
}
