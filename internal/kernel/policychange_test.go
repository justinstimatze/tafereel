package kernel

import (
	"fmt"
	"strings"
	"testing"
)

// A pulse after a policy change names who signed it and what it granted
// or took: a reader learns their own roles moved without reading the
// policy. Nothing since the tip says nothing; a reader with no earlier
// version learns only who signed.
func TestAPolicyChangeNamesItsSignerAndWhatItGrantedOrTook(t *testing.T) {
	f := newFleet(t, map[string][]string{"venus@casey": {"worker", "verifier"}})
	was := f.policy(t)
	doc := was.Doc
	doc.Agents = copyAgents(doc.Agents)
	d := doc.Agents["venus@casey"]
	d.Roles = []string{"worker"}
	doc.Agents["venus@casey"] = d
	jupiter := newSigner("jupiter@casey")
	doc.Agents["jupiter@casey"] = Delegation{Key: pubOf(jupiter), Roles: []string{"worker"}}
	doc.IndependentVerify = true
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	now := f.policy(t)
	want := "policy changed by casey: jupiter@casey granted worker; venus@casey roles verifier,worker -> worker; independent verify on"
	if got := f.r.PolicyChange(now, was.OID); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := f.r.PolicyChange(now, now.OID); got != "" {
		t.Errorf("no change since the tip: %q", got)
	}
	if got := f.r.PolicyChange(now, "0123456789abcdef0123456789abcdef01234567"); got != "policy changed by casey" {
		t.Errorf("an unknown earlier version: %q", got)
	}
	if got := f.r.PolicyChange(Keys{}, was.OID); got != "" {
		t.Errorf("no policy: %q", got)
	}
}

// A grant to many agents at once names the first few and counts the rest,
// so the line stays a line.
func TestALargePolicyChangeIsCountedNotListed(t *testing.T) {
	f := newFleet(t, nil)
	was := f.policy(t)
	doc := was.Doc
	doc.Agents = copyAgents(doc.Agents)
	for i := range 9 {
		id := fmt.Sprintf("a%d@casey", i)
		doc.Agents[id] = Delegation{Key: pubOf(newSigner(id)), Roles: []string{"worker"}}
	}
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	got := f.r.PolicyChange(f.policy(t), was.OID)
	if strings.Count(got, "granted") != policyChangeMax || !strings.HasSuffix(got, "; 3 more (git show refs/tafereel/policy:policy.json)") {
		t.Errorf("%q", got)
	}
}
