package kernel

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

func memberDoc(t *testing.T) PolicyDoc {
	t.Helper()
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, ak, _ := ed25519.GenerateKey(rand.Reader)
	return PolicyDoc{V: 1,
		People: map[string]string{"justin": sshsig.AuthorizedKey(pk.Public().(ed25519.PublicKey))},
		Agents: map[string]Delegation{"ada@justin": {Key: sshsig.AuthorizedKey(ak.Public().(ed25519.PublicKey)), Roles: []string{RoleWorker}, Aliases: []string{AliasOf("Ada")}}},
		Members: map[string]Member{
			"octocat": {Name: "Mona Octocat", Aliases: []string{AliasOf("mona@example.org")}},
			"justin":  {Name: "Justin", Aliases: []string{AliasOf("justin@example.org")}},
		}}
}

// A member is someone the policy knows without a key: assignable, found by
// a hashed alias in any case, and never able to sign. A person keeps their
// member entry, so joining loses nothing.
func TestAMemberIsKnownWithoutAKey(t *testing.T) {
	d := memberDoc(t)
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"octocat", "justin", "ada@justin"} {
		if !d.Known(id) {
			t.Errorf("%s not known", id)
		}
	}
	if d.Known("stranger") {
		t.Error("a stranger is known")
	}
	if got := d.ByAlias("", " MONA@example.org "); got != "octocat" {
		t.Errorf("by email %q", got)
	}
	if got := d.ByAlias("nobody@example.org", "ada"); got != "ada@justin" {
		t.Errorf("an agent by name, after an email that names no one: %q", got)
	}
	if got := d.ByAlias("nobody@example.org"); got != "" {
		t.Errorf("an unknown alias found %q", got)
	}
	if _, ok := d.People["octocat"]; ok {
		t.Fatal("fixture")
	}
	p := &Policy{Doc: d}
	if _, ok := p.Key("octocat"); ok {
		t.Error("a member without a key can sign")
	}
	if strings.Contains(string(mustJSON(t, d)), "mona@example.org") {
		t.Error("the policy holds an email in the clear")
	}
}

// The policy refuses a member it could not tell apart or would leak: a bad
// id, a long name, an alias not hashed, one alias on two members.
func TestABadMemberIsRefused(t *testing.T) {
	cases := map[string]func(*PolicyDoc){
		"id":        func(d *PolicyDoc) { d.Members["Octo Cat"] = Member{} },
		"name":      func(d *PolicyDoc) { d.Members["ana"] = Member{Name: strings.Repeat("a", 65)} },
		"clear":     func(d *PolicyDoc) { d.Members["ana"] = Member{Aliases: []string{"ana@example.org"}} },
		"twice":     func(d *PolicyDoc) { d.Members["ana"] = Member{Aliases: []string{AliasOf("mona@example.org")}} },
		"agent too": func(d *PolicyDoc) { d.Members["ana"] = Member{Aliases: []string{AliasOf("ada")}} },
	}
	for name, edit := range cases {
		d := memberDoc(t)
		edit(&d)
		if err := d.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
