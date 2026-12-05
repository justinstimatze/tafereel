package mcpserver

import (
	"context"
	"testing"
)

// Byte budgets for the tool list as the model receives it (ModelTools): a
// host that loads it whole pays for it on every turn. make tokens counts
// the same lists in tokens; they run about 2.5 bytes a token, so these are
// about 5,200 and 3,600 tokens.
const (
	fullMenuBudget = 13100 // bytes, the menu of an agent holding no lease, tafereel_health included
	heldMenuBudget = 8750  // bytes, the menu while it holds one
)

// The tool list an agent's host loads stays inside its byte budget, with a
// lease held and without: a description or parameter added anywhere is paid
// for on every turn, so growing the list is a decision made here.
func TestTheToolListStaysInsideItsTokenBudget(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	size := func() int {
		t.Helper()
		res, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		b, err := ModelTools(res.Tools)
		if err != nil {
			t.Fatal(err)
		}
		return len(b)
	}
	call(t, cs, "tafereel_pulse", nil) // the menu follows the first fold
	fullN := size()
	if fullN > fullMenuBudget {
		t.Errorf("the full menu is %d bytes as the model receives it, over its budget of %d", fullN, fullMenuBudget)
	}
	if r := call(t, cs, "tafereel_claim", map[string]any{"task": "t1"}); r.IsError {
		t.Fatalf("claim: %s", body(r))
	}
	heldN := size()
	if heldN > heldMenuBudget {
		t.Errorf("the held-lease menu is %d bytes as the model receives it, over its budget of %d", heldN, heldMenuBudget)
	}
	t.Logf("full menu %d bytes, held-lease menu %d bytes", fullN, heldN)
}
