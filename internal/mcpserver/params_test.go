package mcpserver

import (
	"strings"
	"testing"
)

// A call whose arguments the schema refuses, a guessed name or a missing
// one, is told every parameter the tool takes and which are required; a
// call refused for anything else is not.
func TestARefusedArgumentNamesTheParametersTheToolTakes(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	want := "tafereel_comment takes task, text, mentions, reply_to; required: text"
	r := call(t, cs, "tafereel_comment", map[string]any{"task": "t1", "body": "hi"})
	if !r.IsError || !strings.Contains(body(r), want) {
		t.Fatalf("a guessed parameter was answered without the tool's parameters:\n%s", body(r))
	}
	r = call(t, cs, "tafereel_file", map[string]any{"task": "t9", "title": "x"})
	if !r.IsError || !strings.Contains(body(r), "tafereel_file takes task, objective, sections; required: task, sections") {
		t.Fatalf("a missing parameter was answered without the tool's parameters:\n%s", body(r))
	}
	r = call(t, cs, "tafereel_claim", map[string]any{"task": "no-such-task"})
	if !r.IsError || strings.Contains(body(r), " takes ") {
		t.Fatalf("a refusal for another reason named the parameters:\n%s", body(r))
	}
}
