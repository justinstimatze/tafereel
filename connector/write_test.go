package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// sampleSide is the sample workspace as the connector serves it, with the
// tafereel binary its people run in their own terminals.
type sampleSide struct {
	bin, dir string // the binary; the sample's directory (workspace.git, roots, pat.key)
	ws       *workspace
}

func newSampleSide(t *testing.T) *sampleSide {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "tafereel")
	build := exec.Command("go", "build", "-o", bin, "./cmd/tafereel")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := filepath.Join(root, "s")
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	// The connector's side, as main sets it up: a managed clone of the
	// workspace and the roots pinned for it.
	r, err := kernel.OpenManaged(filepath.Join(s, "workspace.git"), filepath.Join(root, "clones"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Sync(); err != nil {
		t.Fatal(err)
	}
	roots, err := loadRoots(filepath.Join(s, "roots"))
	if err != nil {
		t.Fatal(err)
	}
	ws := &workspace{label: "sample", repo: r, roots: roots, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	t.Cleanup(ws.sh.Settle) // before root is removed: a server's first fold saves into the clone in the background
	ws.record(nil, time.Now())
	if err := ws.reload(); err != nil {
		t.Fatal(err)
	}
	return &sampleSide{bin: bin, dir: s, ws: ws}
}

// asPat runs a tafereel verb as pat, a person in the sample, against the
// workspace the connector clones.
func (side *sampleSide) asPat(t *testing.T, env []string, args ...string) string {
	t.Helper()
	return side.as(t, "pat", "pat.key", env, args...)
}

// as runs a tafereel verb as id, signing with the sample's key file.
func (side *sampleSide) as(t *testing.T, id, key string, env []string, args ...string) string {
	t.Helper()
	args = append(args, "-as", id, "-key", filepath.Join(side.dir, key),
		"-repo", filepath.Join(side.dir, "workspace.git"), "-roots", filepath.Join(side.dir, "roots"))
	cmd := exec.Command(side.bin, args...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("tafereel %s: %v %s", args[0], err, out)
	}
	return string(out)
}

// invite adds login to the sample as member id, as tafereel invite does,
// with a stand-in for GitHub's profile lookup.
func (side *sampleSide) invite(t *testing.T, login, id string) {
	t.Helper()
	profiles := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/"+strings.ToLower(login) {
			w.WriteHeader(404)
			return
		}
		fmt.Fprintf(w, `{"login":%q,"id":%d}`, login, ghid(login))
	}))
	defer profiles.Close()
	side.asPat(t, []string{"TAFEREEL_GITHUB_API=" + profiles.URL}, "invite", "-member", id, "-name", "New Bie")
}

// whoami is the connector's answer to tafereel_whoami: its state and the
// key it holds for the person.
func whoami(t *testing.T, cs *mcp.ClientSession) (state, key, grant string) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "tafereel_whoami", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("whoami: %v %+v", err, res)
	}
	var out struct{ State, Key, Grant string }
	b, _ := json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &out)
	return out.State, out.Key, out.Grant
}

// grantedNewbie is the sample with newbie invited, signed in through the
// connector, and the connector's key for them granted by pat with the
// one line whoami gave: everything a person does to write from a chat.
func grantedNewbie(t *testing.T) (*sampleSide, *mcp.ClientSession, string) {
	t.Helper()
	side := newSampleSide(t)
	side.invite(t, "Newbie", "newbie")
	side.ws.syncOnce()
	c := start(t, side.ws)
	_, tok := c.signIn(t, "Newbie", false)
	if tok == "" {
		t.Fatal("the invited login was refused")
	}
	cs, err := c.session(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	state, key, grant := whoami(t, cs)
	if state != "not-granted" || !strings.Contains(grant, "connector@newbie") || !strings.Contains(grant, key) || !strings.Contains(grant, "-limited") {
		t.Fatalf("before the grant whoami says %q, key %q, grant %q", state, key, grant)
	}
	if out, refused := run(t, cs, "tafereel_comment", map[string]any{"task": "c4", "text": "before any grant"}); !refused {
		t.Fatalf("a write before the grant was taken: %s", out)
	} else if !strings.Contains(out, "connector@newbie") {
		t.Fatalf("a write before the grant is refused without naming whom to grant: %s", out)
	}
	side.asPat(t, nil, "grant", "-agent", "connector@newbie", "-agent-key", key, "-personal", "-limited")
	side.ws.syncOnce()
	if state, again, _ := whoami(t, cs); state != "personal" || again != key {
		t.Fatalf("after the grant whoami says %q with key %q, want personal with %q", state, again, key)
	}
	return side, cs, key
}

// writesBy lists what agent signed in the workspace the connector pushed
// to, as "<kind> <task>", read with the sample's pinned roots.
func (side *sampleSide) writesBy(t *testing.T, agent string) map[string]bool {
	t.Helper()
	r := kernel.OpenRepo(filepath.Join(side.dir, "workspace.git"))
	pol, err := r.LoadPolicy(side.ws.roots)
	if err != nil {
		t.Fatal(err)
	}
	evs, _, err := r.ReadLanes(pol, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, e := range evs {
		if e.Agent == agent {
			out[e.Kind+" "+e.Task] = true
		}
	}
	return out
}

// A person added with invite writes from a hosted chat with nothing
// installed: the connector holds a key for them, whoami gives the one grant
// line, and once a person runs it their comment, answer and filing reach
// the workspace, each signed by connector@<them>.
func TestAPersonJoinedByInviteCommentsAnswersAndFilesThroughTheConnector(t *testing.T) {
	side, cs, _ := grantedNewbie(t)
	side.as(t, "desk@pat", "desk.key", nil, "ask", "-task", "c4", "-to", "newbie", "-text", "is the second validation still needed?")
	side.ws.syncOnce()
	const q = "is the second validation still needed?"
	if pulse := first(run(t, cs, "tafereel_pulse", map[string]any{})); !strings.Contains(pulse, q) {
		t.Fatalf("the question to newbie is not in their chat's pulse:\n%s", pulse)
	}

	writes := []struct {
		tool string
		args map[string]any
		want string // the signed event it leaves: kind and task
	}{
		{"tafereel_comment", map[string]any{"task": "c4", "text": "looked at this from my phone"}, kernel.KindComment + " c4"},
		{"tafereel_question", map[string]any{"task": "c4", "answers": "Q1", "text": "no, drop it"}, kernel.KindAnswer + " c4"},
		{"tafereel_file", map[string]any{"task": "c9", "objective": "checkout", "sections": map[string]any{
			"spec": "Remember the last card used.", "done-when": "- [ ] the review step preselects it"}}, kernel.KindFile + " c9"},
	}
	for _, w := range writes {
		if out, refused := run(t, cs, w.tool, w.args); refused {
			t.Fatalf("%s through the connector was refused: %s", w.tool, out)
		}
		if got := side.writesBy(t, "connector@newbie"); !got[w.want] {
			t.Fatalf("%s left no %s signed by connector@newbie in the workspace; it holds %v", w.tool, w.want, got)
		}
	}
	if brief := first(run(t, cs, "tafereel_brief", map[string]any{"task": "c4"})); !strings.Contains(brief, "answered questions: 1") {
		t.Fatalf("the answer did not close the question:\n%s", brief)
	}
	if pulse := first(run(t, cs, "tafereel_pulse", map[string]any{})); strings.Contains(pulse, q) {
		t.Fatalf("the answered question still waits on newbie:\n%s", pulse)
	}
}

// Retiring the connector's grant ends its writes at the connector's next
// sync: the next comment is refused, though reads go on.
func TestRetiringTheConnectorGrantRefusesTheNextWriteAtOnce(t *testing.T) {
	side, cs, _ := grantedNewbie(t)
	if out, refused := run(t, cs, "tafereel_comment", map[string]any{"task": "c4", "text": "while granted"}); refused {
		t.Fatalf("a granted comment was refused: %s", out)
	}
	side.asPat(t, nil, "grant", "-agent", "connector@newbie", "-retire")
	side.ws.syncOnce()
	if out, refused := run(t, cs, "tafereel_comment", map[string]any{"task": "c4", "text": "after the retire"}); !refused {
		t.Fatalf("a comment after the grant was retired was taken: %s", out)
	}
	if out, refused := run(t, cs, "tafereel_pulse", map[string]any{}); refused {
		t.Fatalf("reads stopped with the grant: %s", out)
	}
}
