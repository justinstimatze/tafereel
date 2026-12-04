package mcpserver

import (
	"strings"
	"testing"
)

// An agent releasing through the MCP server gives a stall reason, and the
// next brief names it; a reason outside the list is refused, naming the list.
func TestAReleaseReasonFromMCPReachesTheBrief(t *testing.T) {
	f := newFixture(t, "t1")
	ws, _ := connect(t, f)
	if r := call(t, ws, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatal(body(r))
	}
	if r := call(t, ws, "tafereel_release", map[string]any{"handoff": "x", "reason": "bored"}); !r.IsError || !strings.Contains(body(r), "needs-person") {
		t.Fatalf("an unknown reason: %s", body(r))
	}
	if r := call(t, ws, "tafereel_release", map[string]any{"handoff": "the build image is gone", "reason": "tooling-failed"}); r.IsError {
		t.Fatal(body(r))
	}
	if b := body(call(t, ws, "tafereel_brief", map[string]any{"task": "t1"})); !strings.Contains(b, "stalled: tooling-failed") {
		t.Fatalf("the brief does not name the reason:\n%s", b)
	}
}
