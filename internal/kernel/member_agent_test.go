package kernel

import (
	"strings"
	"testing"
)

// withMemberAgent adds the invited member newbie (no key) and, granted by
// alex, the personal agent connector@newbie: the remote connector's agent
// for someone who joined by invite alone.
func withMemberAgent(t *testing.T, f *fleet) (Signer, *Policy) {
	t.Helper()
	p := f.policy(t)
	doc := p.Doc
	doc.Members = map[string]Member{"newbie": {Name: "New Bie"}}
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	agent := newSigner("connector@newbie")
	doc.Agents = copyAgents(p.Doc.Agents)
	doc.Agents["connector@newbie"] = Delegation{Key: pubOf(agent), Personal: true}
	if _, err := f.r.WritePolicy(f.people["alex"], doc, f.roots, 21); err == nil {
		t.Fatal("an invited member's personal agent was granted without -limited")
	}
	doc.Agents["connector@newbie"] = Delegation{Key: pubOf(agent), Personal: true, Limited: true}
	if _, err := f.r.WritePolicy(f.people["alex"], doc, f.roots, 21); err != nil {
		t.Fatalf("a person could not grant an invited member's personal agent: %v", err)
	}
	return agent, f.policy(t)
}

// An invited member's personal agent files, asks, answers and comments,
// and steers nothing else: closing, statuses, fields, redacting, holding
// and objectives stay with agents of people who hold a key.
func TestAMembersPersonalAgentFilesAndTalksButSteersNothingElse(t *testing.T) {
	f := newFleet(t, nil)
	agent, pol := withMemberAgent(t, f)
	for _, k := range []string{KindFile, KindAsk, KindAnswer, KindComment} {
		if !MayWrite(pol, agent.Agent, k, 100) {
			t.Fatalf("a member's personal agent may not write %s", k)
		}
	}
	for _, k := range []string{KindClose, KindStatus, KindFields, KindRedact, KindHold, KindUnhold, KindPatch, KindEvidence} {
		if MayWrite(pol, agent.Agent, k, 100) {
			t.Fatalf("a member's personal agent may write %s", k)
		}
	}
	if _, err := f.r.WriteObjective(agent, "ship", Objective{V: 1, Title: "Member's"}, pol, 100); err == nil {
		t.Fatal("a member's personal agent set an objective")
	}
	// A keyed person's personal agent keeps the whole personal level.
	desk := newSigner("desk@justin")
	doc := pol.Doc
	doc.Agents = copyAgents(pol.Doc.Agents)
	doc.Agents["desk@justin"] = Delegation{Key: pubOf(desk), Personal: true}
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 30); err != nil {
		t.Fatal(err)
	}
	if !MayWrite(f.policy(t), "desk@justin", KindClose, 100) {
		t.Fatal("a person's own personal agent lost the personal level")
	}
}

// A limited personal agent of a person who holds a key (the connector's,
// whose key sits on a host) files and talks and steers nothing else: a
// stolen host cannot close, redact, hold or set objectives as that person.
func TestALimitedAgentOfAKeyedPersonFilesAndTalksButSteersNothingElse(t *testing.T) {
	f := newFleet(t, nil)
	p := f.policy(t)
	agent := newSigner("connector@justin")
	doc := p.Doc
	doc.Agents = copyAgents(p.Doc.Agents)
	doc.Agents["connector@justin"] = Delegation{Key: pubOf(agent), Personal: true, Limited: true}
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	pol := f.policy(t)
	for _, k := range []string{KindFile, KindAsk, KindAnswer, KindComment} {
		if !MayWrite(pol, agent.Agent, k, 100) {
			t.Fatalf("a limited agent may not write %s", k)
		}
	}
	for _, k := range []string{KindClose, KindStatus, KindFields, KindRedact, KindHold, KindUnhold} {
		if MayWrite(pol, agent.Agent, k, 100) {
			t.Fatalf("a limited agent of a keyed person may write %s", k)
		}
	}
	if _, err := f.r.WriteObjective(agent, "ship", Objective{V: 1, Title: "From a stolen host"}, pol, 100); err == nil {
		t.Fatal("a limited agent set an objective")
	}
	doc = pol.Doc
	doc.Agents = copyAgents(pol.Doc.Agents)
	doc.Agents["w@justin"] = Delegation{Key: pubOf(newSigner("w@justin")), Roles: []string{RoleWorker}, Limited: true}
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 30); err == nil {
		t.Fatal("a task agent was granted as limited, which only a personal agent can be")
	}
}

// A task agent still answers to a person with a key: none may act for an
// invited member.
func TestATaskAgentCannotActForAnInvitedMember(t *testing.T) {
	f := newFleet(t, nil)
	p := f.policy(t)
	doc := p.Doc
	doc.Members = map[string]Member{"newbie": {Name: "New Bie"}}
	doc.Agents = copyAgents(p.Doc.Agents)
	doc.Agents["w@newbie"] = Delegation{Key: pubOf(newSigner("w@newbie")), Roles: []string{RoleWorker}}
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 20); err == nil || !strings.Contains(err.Error(), "not a person") {
		t.Fatalf("a worker was granted for an invited member: %v", err)
	}
}

// An invited member has no key to sign with, so any person grants or
// retires their personal agent; a person's own agents stay theirs alone.
func TestAnyPersonGrantsAMembersAgentButOnlyAPersonTheirOwn(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@justin": {RolePlanner}})
	_, pol := withMemberAgent(t, f) // granted by alex
	doc := pol.Doc
	doc.Agents = copyAgents(pol.Doc.Agents)
	d := doc.Agents["connector@newbie"]
	d.RetiredAt = 50
	doc.Agents["connector@newbie"] = d
	if _, err := f.r.WritePolicy(f.people["justin"], doc, f.roots, 50); err != nil {
		t.Fatalf("justin could not retire the member's agent alex granted: %v", err)
	}
	doc = f.policy(t).Doc
	doc.Agents = copyAgents(doc.Agents)
	pl := doc.Agents["plan@justin"]
	pl.RetiredAt = 60
	doc.Agents["plan@justin"] = pl
	if _, err := f.r.WritePolicy(f.people["alex"], doc, f.roots, 60); err == nil {
		t.Fatal("alex retired justin's own agent")
	}
}
