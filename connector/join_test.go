package main

import (
	"context"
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

// A person invited with tafereel invite joins through the connector alone:
// once the connector's managed clone syncs the new policy, their GitHub
// sign-in reaches pulse and brief. They run no git and no keygen; the
// inviter's invite and the connector's own sync are the whole of joining.
func TestAPersonAddedWithInviteReachesPulseThroughTheConnectorWithoutGitOrKeygen(t *testing.T) {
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
	c := start(t, ws)
	if cb, tok := c.signIn(t, "Newbie", false); tok != "" {
		t.Fatalf("a login nobody invited signed in: %s", cb.Status)
	}

	// The inviter's side: one invite, written to the workspace.
	// GitHub, as invite asks it for the login's account.
	profiles := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/newbie" {
			w.WriteHeader(404)
			return
		}
		fmt.Fprintf(w, `{"login":"Newbie","id":%d}`, ghid("Newbie"))
	}))
	defer profiles.Close()
	invite := exec.Command(bin, "invite", "-member", "newbie", "-name", "New Bie",
		"-as", "pat", "-key", filepath.Join(s, "pat.key"), "-repo", filepath.Join(s, "workspace.git"), "-roots", filepath.Join(s, "roots"))
	invite.Env = append(os.Environ(), "TAFEREEL_GITHUB_API="+profiles.URL)
	if out, err := invite.CombinedOutput(); err != nil {
		t.Fatalf("invite: %v %s", err, out)
	}

	ws.syncOnce()
	cb, tok := c.signIn(t, "Newbie", false)
	if tok == "" {
		t.Fatalf("the invited login was refused after the connector synced: %s", cb.Status)
	}
	cs, err := c.session(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"tafereel_pulse", "tafereel_backlog"} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: map[string]any{}})
		if err != nil || res.IsError {
			t.Fatalf("%s for the invited person: %v %+v", tool, err, res)
		}
		if text := res.Content[0].(*mcp.TextContent).Text; strings.Contains(text, "sync is failing") {
			t.Fatalf("%s:\n%s", tool, text)
		}
	}
}
