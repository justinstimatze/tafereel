package mcpserver

import (
	"context"
	"crypto/ed25519"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// connectPersonal serves a person's own agent in personal mode on f.
func connectPersonal(t *testing.T, f fixture) *mcp.ClientSession {
	t.Helper()
	desk := signer("desk")
	f.keys[desk.Agent] = desk.Key.Public().(ed25519.PublicKey)
	now := f.now
	if now == nil {
		now = func() int64 { return 1000 }
	}
	srv, err := New(Config{Repo: f.repo, Signer: desk, Personal: true, Now: now,
		Auth: func() (kernel.Auth, error) { return f.keys, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.MCP().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "desktop"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// A person's own agent holds a task its worker is on. The worker's patch,
// evidence and renew are refused naming who held it and why; its release
// goes through; nobody can claim it again until the person lifts the hold.
func TestAPersonsHoldRefusesTheHoldersWritesButNotItsRelease(t *testing.T) {
	f := newFixture(t, "t1")
	at := int64(1000)
	f.now = func() int64 { return at }
	ws, _ := connect(t, f)
	desk := connectPersonal(t, f)
	if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t1", "ttl": 600}); r.IsError {
		t.Fatal(body(r))
	}
	if r := call(t, desk, "tafereel_hold", map[string]any{"task": "t1", "text": "the customer pulled the request"}); r.IsError {
		t.Fatal(body(r))
	}
	at += 10
	for name, args := range map[string]map[string]any{
		"tafereel_patch":    {"section": "notes", "text": "more", "base": ""},
		"tafereel_evidence": {"text": "ran it"},
		"tafereel_renew":    {"ttl": 600},
	} {
		r := call(t, ws, name, args)
		if !r.IsError || !strings.Contains(body(r), "desk held t1") || !strings.Contains(body(r), "the customer pulled the request") {
			t.Errorf("%s while held: %s", name, body(r))
		}
	}
	if b := body(call(t, ws, "tafereel_brief", map[string]any{"task": "t1"})); !strings.Contains(b, "HELD by desk") {
		t.Errorf("the brief does not say it is held:\n%s", b)
	}
	if r := call(t, ws, "tafereel_release", map[string]any{"handoff": "stopped at the hold; nothing half-written"}); r.IsError {
		t.Fatalf("release while held: %s", body(r))
	}
	if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t1"}); !r.IsError || !strings.Contains(body(r), "desk held t1") {
		t.Fatalf("claim while held: %s", body(r))
	}
	if r := call(t, desk, "tafereel_unhold", map[string]any{"task": "t1"}); r.IsError {
		t.Fatal(body(r))
	}
	if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatalf("claim after the lift: %s", body(r))
	}
}

// A hold stops the heartbeat with the rest of the holder's writes, so its
// lease runs out and a reap returns the task. The hold outlasts the reap:
// claim and next still pass the task over until the person lifts it.
func TestAHeldTaskIsUnclaimableUntilLiftedEvenAfterAReap(t *testing.T) {
	f := newFixture(t, "t1")
	at := int64(1000)
	f.now = func() int64 { return at }
	ws, _ := connect(t, f)
	desk := connectPersonal(t, f)
	if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t1", "ttl": 100}); r.IsError {
		t.Fatal(body(r))
	}
	if r := call(t, desk, "tafereel_hold", map[string]any{"task": "t1", "text": "wait for the audit"}); r.IsError {
		t.Fatal(body(r))
	}
	at = 1080 // past half the lease: a write would beat, were it allowed
	if r := call(t, ws, "tafereel_evidence", map[string]any{"text": "still going"}); !r.IsError {
		t.Fatal("evidence while held was accepted")
	}
	at = 1200
	if err := f.repo.Reap(f.planner, "t1", at, f.keys); err != nil {
		t.Fatalf("reap after the hold let the lease run out: %v", err)
	}
	ws, _ = connect(t, f) // a fresh session: the reap was not this server's own move
	if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t1"}); !r.IsError || !strings.Contains(body(r), "wait for the audit") {
		t.Fatalf("claim after the reap: %s", body(r))
	}
	if r := call(t, ws, "tafereel_next", map[string]any{}); !r.IsError && strings.Contains(body(r), `"task":"t1"`) {
		t.Fatalf("next offered the held task: %s", body(r))
	}
	if r := call(t, desk, "tafereel_unhold", map[string]any{"task": "t1"}); r.IsError {
		t.Fatal(body(r))
	}
	if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatalf("claim after the lift: %s", body(r))
	}
}
