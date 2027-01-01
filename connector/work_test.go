package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// workSignIn signs login in at the coding sessions' address.
func (c *connector) workSignIn(t *testing.T, login string) tokens {
	t.Helper()
	_, tok := c.signInWith(t, login, false, nil, url.Values{"resource": {c.url + workPath}})
	if tok.AccessToken == "" {
		t.Fatalf("%s was refused at %s", login, workPath)
	}
	return tok
}

// grantedCloud is the sample with pat's cloud sessions signed in and their key
// granted by the line whoami gave.
func grantedCloud(t *testing.T) (*sampleSide, *connector, *mcp.ClientSession, tokens) {
	t.Helper()
	side := newSampleSide(t)
	side.invite(t, "Pat", "pat")
	side.ws.syncOnce()
	c := start(t, side.ws)
	tok := c.workSignIn(t, "Pat")
	cs, err := c.sessionAt(t, tok.AccessToken, workPath)
	if err != nil {
		t.Fatal(err)
	}
	state, key, grant := whoami(t, cs)
	if state != "not-granted" || !strings.Contains(grant, "-agent cloud@pat ") || !strings.HasSuffix(grant, "-roles worker") {
		t.Fatalf("before the grant whoami says %q, grant %q", state, grant)
	}
	if out, refused := run(t, cs, "tafereel_claim", map[string]any{"task": "c4"}); !refused {
		t.Fatalf("a claim before the grant was taken: %s", out)
	}
	side.asPat(t, nil, "grant", "-agent", "cloud@pat", "-agent-key", key, "-roles", "worker")
	side.ws.syncOnce()
	if state, _, _ := whoami(t, cs); state != "task-agent" {
		t.Fatalf("after the grant whoami says %q, want task-agent", state)
	}
	return side, c, cs, tok
}

// A cloud session claims a ready task, adds evidence and releases it, each
// signed cloud@<person> in the workspace, and nothing signed by the
// person or by their chat.
func TestACloudSessionClaimsAddsEvidenceAndReleasesAsItsOwnIdentity(t *testing.T) {
	side, _, cs, _ := grantedCloud(t)
	before := len(side.writesBy(t, "pat")) + len(side.writesBy(t, "connector@pat"))
	for _, w := range []struct {
		tool string
		args map[string]any
	}{
		{"tafereel_claim", map[string]any{"task": "c4"}},
		{"tafereel_renew", map[string]any{"ttl": 1800}},
		{"tafereel_evidence", map[string]any{"text": "ran the tests: 12 passed"}},
		{"tafereel_release", map[string]any{"handoff": "done; ready for a verifier"}},
	} {
		if out, refused := run(t, cs, w.tool, w.args); refused {
			t.Fatalf("%s was refused: %s", w.tool, out)
		}
		if w.tool == "tafereel_claim" {
			r := kernel.OpenRepo(side.dir + "/workspace.git")
			pol, err := r.LoadPolicy(side.ws.roots)
			if err != nil {
				t.Fatal(err)
			}
			ls, err := r.List(kernel.ClaimPrefix, pol)
			if err != nil {
				t.Fatal(err)
			}
			held := ""
			for _, l := range ls {
				if l.Task == "c4" {
					held = l.Holder
				}
			}
			if held != "cloud@pat" {
				t.Fatalf("the workspace says %q holds c4, want cloud@pat", held)
			}
		}
	}
	if got := side.writesBy(t, "cloud@pat"); !got[kernel.KindEvidence+" c4"] {
		t.Fatalf("no evidence on c4 signed by cloud@pat; it signed %v", got)
	}
	if after := len(side.writesBy(t, "pat")) + len(side.writesBy(t, "connector@pat")); after != before {
		t.Fatalf("the session's work signed %d events as the person or their chat", after-before)
	}
}

// The identity holds one task at a time, whichever session asks, and may
// not verify, close or set objectives.
func TestACloudSessionHoldsOneTaskAndIsOfferedNoVerify(t *testing.T) {
	_, _, cs, _ := grantedCloud(t)
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		for _, no := range []string{"verify", "status", "reopen", "objective", "redact", "hold", "resolve", "fields"} {
			if strings.Contains(tool.Name, no) {
				t.Errorf("a cloud session is offered %s", tool.Name)
			}
		}
	}
	if out, refused := run(t, cs, "tafereel_claim", map[string]any{"task": "c4"}); refused {
		t.Fatalf("claim: %s", out)
	}
	if out, refused := run(t, cs, "tafereel_next", map[string]any{}); !refused || !strings.Contains(out, "c4") {
		t.Fatalf("a second task while c4 is held: refused %v, %s", refused, out)
	}
}

// A coding session's token opens only its own address and a chat's only
// its own, so a session cannot answer as its person and a chat takes no
// work; and a refresh cannot shed the mark that keeps them apart.
func TestACodingSessionsTokenAndAChatsNeverStandInForEachOther(t *testing.T) {
	side := newSampleSide(t)
	side.invite(t, "Pat", "pat")
	side.ws.syncOnce()
	c := start(t, side.ws)
	work := c.workSignIn(t, "Pat")
	_, chat := c.signInAs(t, "Pat", false)
	if _, err := c.sessionAt(t, work.AccessToken, chatPath); err == nil {
		t.Error("a coding session's token opened the chat's address")
	}
	if _, err := c.sessionAt(t, chat.AccessToken, workPath); err == nil {
		t.Error("a chat's token opened the coding sessions' address")
	}
	cs, err := c.session(t, chat.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	_, chatKey, grant := whoami(t, cs)
	if !strings.Contains(grant, "connector@pat") {
		t.Errorf("the chat's grant line is %q", grant)
	}
	ws, err := c.sessionAt(t, work.AccessToken, workPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, workKey, _ := whoami(t, ws); workKey == chatKey {
		t.Error("the chat and the coding sessions share one key")
	}
	res, err := c.c.PostForm(c.url+"/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {work.RefreshToken},
		"client_id": {work.client}, "scope": {"workspace:sample"}})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode == http.StatusOK {
		t.Error("a refresh turned a coding session's token into a chat's")
	}
	if again := c.refresh(t, work.client, work.RefreshToken); again.AccessToken == "" {
		t.Errorf("an ordinary refresh of a coding session's token failed: %s", again.Error)
	}
}

// A connector started without its keys folder signs with a new key while
// the policy still holds the old one. Until that key is granted, its
// writes on a task the session holds are refused, and the task stays
// readable for everyone else.
func TestAConnectorThatLostItsKeysWritesNothingUntilTheNewOneIsGranted(t *testing.T) {
	side, _, cs, _ := grantedCloud(t)
	if out, refused := run(t, cs, "tafereel_claim", map[string]any{"task": "c4"}); refused {
		t.Fatalf("the claim was refused: %s", out)
	}
	c := start(t, side.ws)
	cs, err := c.sessionAt(t, c.workSignIn(t, "Pat").AccessToken, workPath)
	if err != nil {
		t.Fatal(err)
	}
	for tool, args := range map[string]map[string]any{
		"tafereel_evidence": {"text": "ran the tests: 12 passed"},
		"tafereel_renew":    {"ttl": 1800},
		"tafereel_release":  {"handoff": "done; ready for a verifier"},
	} {
		if out, refused := run(t, cs, tool, args); !refused || !strings.Contains(out, "not the key on record") {
			t.Errorf("%s signed with a key nobody granted: refused %v, %s", tool, refused, out)
		}
	}
	if brief := side.asPat(t, nil, "brief", "-task", "c4"); !strings.Contains(brief, "cloud@pat") {
		t.Fatalf("the task's holder is no longer shown to others:\n%s", brief)
	}
}
