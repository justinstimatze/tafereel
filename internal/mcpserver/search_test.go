package mcpserver

import (
	"slices"
	"strings"
	"testing"
)

// A worker finds a task by a word in its done-when over tafereel_search, on
// the full menu and on the menu it keeps while it holds a lease.
func TestTafereelSearchIsOfferedWithAndWithoutALease(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	cs, _ := connect(t, f)
	if !slices.Contains(tools(t, cs), "tafereel_search") {
		t.Fatal("no tafereel_search on the full menu")
	}
	if got := body(call(t, cs, "tafereel_search", map[string]any{"query": "T2 works"})); !strings.Contains(got, "t2 open · 2 of 2 words") || !strings.Contains(got, "in done-when") {
		t.Fatalf("search:\n%s", got)
	}
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatal(body(r))
	}
	if !slices.Contains(tools(t, cs), "tafereel_search") {
		t.Fatal("no tafereel_search while holding a lease")
	}
}
