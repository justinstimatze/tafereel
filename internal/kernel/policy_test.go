package kernel

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

type fleet struct {
	r      Repo
	people map[string]Signer
	agents map[string]Signer
	roots  []ed25519.PublicKey
}

func pubOf(s Signer) string { return sshsig.AuthorizedKey(s.Key.Public().(ed25519.PublicKey)) }

// newFleet writes a first policy: casey and alex are people; each agent id
// maps to the roles it is delegated.
func newFleet(t *testing.T, roles map[string][]string) *fleet {
	t.Helper()
	f := &fleet{r: newRepo(t), people: map[string]Signer{}, agents: map[string]Signer{}}
	doc := PolicyDoc{V: 1, People: map[string]string{}, Agents: map[string]Delegation{}}
	for _, p := range []string{"casey", "alex"} {
		f.people[p] = newSigner(p)
		doc.People[p] = pubOf(f.people[p])
	}
	f.roots = []ed25519.PublicKey{f.people["casey"].Key.Public().(ed25519.PublicKey)}
	for id, rs := range roles {
		f.agents[id] = newSigner(id)
		doc.Agents[id] = Delegation{Key: pubOf(f.agents[id]), Roles: rs}
	}
	// Agents for alex must be minted by alex, so write casey's first.
	mine := PolicyDoc{V: 1, People: doc.People, Agents: map[string]Delegation{}}
	for id, d := range doc.Agents {
		if Principal(id) == "casey" {
			mine.Agents[id] = d
		}
	}
	if _, err := f.r.WritePolicy(f.people["casey"], mine, f.roots, 10); err != nil {
		t.Fatal(err)
	}
	if len(mine.Agents) != len(doc.Agents) {
		if _, err := f.r.WritePolicy(f.people["alex"], doc, f.roots, 11); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// strict turns on independent verification, signed by casey.
func (f *fleet) strict(t *testing.T) *Policy {
	t.Helper()
	doc := f.policy(t).Doc
	doc.IndependentVerify = true
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 12); err != nil {
		t.Fatal(err)
	}
	return f.policy(t)
}

func (f *fleet) policy(t *testing.T) *Policy {
	t.Helper()
	p, err := f.r.LoadPolicy(f.roots)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPolicyChainRules(t *testing.T) {
	f := newFleet(t, map[string][]string{"w1@casey": {RoleWorker}, "w9@alex": {RoleWorker}})
	p := f.policy(t)

	// An agent is not a person: it cannot write policy, so it cannot mint a
	// verifier for itself.
	self := p.Doc
	self.Agents = copyAgents(p.Doc.Agents)
	d := self.Agents["w1@casey"]
	d.Roles = []string{RoleWorker, RoleVerifier}
	self.Agents["w1@casey"] = d
	if _, err := f.r.WritePolicy(f.agents["w1@casey"], self, f.roots, 20); err == nil {
		t.Fatal("an agent wrote policy")
	}
	// A person cannot change another person's agents.
	if _, err := f.r.WritePolicy(f.people["alex"], self, f.roots, 21); err == nil || !strings.Contains(err.Error(), "only \"casey\"") {
		t.Fatalf("alex changed casey's agent: %v", err)
	}
	// The principal can.
	if _, err := f.r.WritePolicy(f.people["casey"], self, f.roots, 22); err != nil {
		t.Fatal(err)
	}
	if !f.policy(t).Can("w1@casey", RoleVerifier, 30) {
		t.Fatal("casey's grant did not take")
	}
	// A first version signed by an unpinned key is not trusted.
	other := newRepo(t)
	stranger := newSigner("mallory")
	doc := PolicyDoc{V: 1, People: map[string]string{"mallory": pubOf(stranger)}}
	if _, err := other.WritePolicy(stranger, doc, f.roots, 10); err == nil {
		t.Fatal("unpinned genesis accepted")
	}
}

// A version written around WritePolicy, signed by an agent, breaks the chain
// on read: the reader trusts nothing after it.
func TestHandWrittenPolicyVersionBreaksTheChain(t *testing.T) {
	f := newFleet(t, map[string][]string{"w1@casey": {RoleWorker}})
	p := f.policy(t)
	evil := p.Doc
	evil.Agents = copyAgents(p.Doc.Agents)
	d := evil.Agents["w1@casey"]
	d.Roles = []string{RoleWorker, RoleVerifier}
	evil.Agents["w1@casey"] = d
	body := `{"v":1,"people":` + jsonOf(evil.People) + `,"agents":` + jsonOf(evil.Agents) + `}`
	blob, _ := f.r.git(body, "hash-object", "-w", "--stdin")
	tree, _ := f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tpolicy.json\n", "mktree")
	oid, err := f.r.signedCommit(f.agents["w1@casey"], strings.TrimSpace(tree), p.OID, "tafereel policy\n", 40)
	if err != nil {
		t.Fatal(err)
	}
	f.r.git("", "update-ref", PolicyRef, oid, p.OID)
	if _, err := f.r.LoadPolicy(f.roots); err == nil {
		t.Fatal("a policy version signed by an agent was accepted")
	}
}

// A worker whose delegation expires mid-task is fenced: evidence it signed
// before the expiry counts, evidence after it is dropped on read, and it
// cannot renew the lease to keep holding the task. It may still release.
func TestAWriteAfterTheDelegationExpiresIsRefused(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@casey": {RolePlanner}})
	run := newSigner("run@casey")
	doc := f.policy(t).Doc
	doc.Agents = copyAgents(doc.Agents)
	doc.Agents[run.Agent] = Delegation{Key: pubOf(run), Roles: []string{RoleWorker}, Expires: 150}
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	p := f.policy(t)
	mustAppend(t, f.r, f.agents["plan@casey"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] x"}}, 90)
	if err := f.r.MakeReady(p, f.agents["plan@casey"], "t1", "", 0, 95); err != nil {
		t.Fatal(err)
	}
	l, err := f.r.Claim(run, "t1", 60, 100, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Append(run, l.Epoch, Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "before"}, 140); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Append(run, l.Epoch, Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "after"}, 155); err != nil {
		t.Fatal(err)
	}
	st, _, err := NewReader(f.r, p).Read()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range st.Tasks["t1"].Evidence {
		got = append(got, e.Text)
	}
	if strings.Join(got, ",") != "before" {
		t.Fatalf("evidence that counted: %v, want only the write before the expiry", got)
	}
	if _, err := f.r.Renew(run, "t1", 60, 155, p); !errors.Is(err, ErrRole) {
		t.Fatalf("an expired runner renewed its lease: %v", err)
	}
	if err := f.r.Release(run, "t1", "delegation expired", 156, p); err != nil {
		t.Fatalf("an expired runner could not hand the task back: %v", err)
	}
}

// One test per row of DESIGN.md's role table, for the writes the policy gates.
func TestRolesGateWrites(t *testing.T) {
	f := newFleet(t, map[string][]string{
		"plan@casey": {RolePlanner}, "w1@casey": {RoleWorker}, "judge@casey": {RoleJudge},
	})
	p := f.policy(t)
	r, A := f.r, f.agents
	// planner and worker file (a worker reports what it finds); a judge's
	// filing is dropped on read.
	fid := mustAppend(t, r, A["plan@casey"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1", "done-when": "- [ ] x"}}, 100)
	mustAppend(t, r, A["judge@casey"], Event{Kind: KindFile, Task: "t2", Sections: map[string]string{"spec": "judge filed"}}, 101)
	mustAppend(t, r, A["w1@casey"], Event{Kind: KindFile, Task: "t3", Sections: map[string]string{"spec": "worker found this"}}, 101)
	// a worker resolving is dropped; a judge resolving counts.
	mustAppend(t, r, A["w1@casey"], Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "a", Base: fid}, 102)
	mustAppend(t, r, A["plan@casey"], Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "b", Base: fid}, 103)
	st, _, err := NewReader(r, p).Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks["t3"] == nil {
		t.Error("a worker's filing was dropped")
	}
	if st.Tasks["t2"] != nil {
		t.Error("a judge's filing counted")
	}
	c := st.Tasks["t1"].Contested
	if len(c) != 1 {
		t.Fatalf("contested %+v", c)
	}
	mustAppend(t, r, A["w1@casey"], Event{Kind: KindResolve, Task: "t1", Section: "spec", Winner: c[0].Proposed.ID}, 104)
	st, _, _ = NewReader(r, p).Read()
	if len(st.Tasks["t1"].Contested) != 1 {
		t.Error("a worker's resolve counted")
	}
	mustAppend(t, r, A["judge@casey"], Event{Kind: KindResolve, Task: "t1", Section: "spec", Winner: c[0].Proposed.ID}, 105)
	st, _, _ = NewReader(r, p).Read()
	if len(st.Tasks["t1"].Contested) != 0 {
		t.Error("the judge's resolve did not count")
	}
	// ready and withdrawing need a planner; claim needs a worker.
	if err := r.MakeReady(p, A["w1@casey"], "t1", "", 0, 106); !errors.Is(err, ErrRole) {
		t.Errorf("worker made ready: %v", err)
	}
	if err := r.MakeReady(p, A["plan@casey"], "t1", "", 0, 106); err != nil {
		t.Fatal(err)
	}
	if err := r.UnreadyAll(p, A["w1@casey"], []string{"t1"}, 106); !errors.Is(err, ErrRole) {
		t.Errorf("worker withdrew a ready task: %v", err)
	}
	if _, err := r.Claim(A["plan@casey"], "t1", 60, 107, p); !errors.Is(err, ErrRole) {
		t.Errorf("planner claimed: %v", err)
	}
	if _, err := r.Claim(A["w1@casey"], "t1", 60, 107, p); err != nil {
		t.Fatal(err)
	}
}

// A task off the ready queue when it is verified keeps its lease history,
// so the work its holder wrote under the lease still counts once it is Done.
func TestVerifyingATaskOffTheQueueKeepsItsLeaseHistory(t *testing.T) {
	f := newFleet(t, map[string][]string{
		"plan@casey": {RolePlanner}, "w1@casey": {RoleWorker}, "v1@casey": {RoleVerifier}})
	p := f.policy(t)
	r, A := f.r, f.agents
	fid := mustAppend(t, r, A["plan@casey"], Event{Kind: KindFile, Task: "t1",
		Sections: map[string]string{"spec": "s", "done-when": "- [ ] it works"}}, 100)
	if err := r.MakeReady(p, A["plan@casey"], "t1", "", 0, 101); err != nil {
		t.Fatal(err)
	}
	l, err := r.Claim(A["w1@casey"], "t1", 600, 102, p)
	if err != nil {
		t.Fatal(err)
	}
	ticked := mustAppend(t, r, A["w1@casey"], Event{Kind: KindPatch, Task: "t1", Section: "done-when", Base: fid, Fence: l.Epoch,
		Text: "- [x] it works · run:check-1"}, 103)
	if err := r.Release(A["w1@casey"], "t1", "done", 104, p); err != nil {
		t.Fatal(err)
	}
	if err := r.UnreadyAll(p, A["plan@casey"], []string{"t1"}, 105); err != nil {
		t.Fatal(err)
	}
	read := func() *State {
		st, _, err := NewReader(r, p).Read()
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if err := r.Verify(A["v1@casey"], "t1", read(), 106, p); err != nil {
		t.Fatal(err)
	}
	task := read().Tasks["t1"]
	if task.Done == nil || task.Sections["done-when"].Current.ID != ticked {
		t.Fatalf("after Done the worker's ticked done-when was fenced out: done-when %s, not done: %q",
			task.Sections["done-when"].Current.ID, task.NotDone)
	}
}

// Where the policy requires independent verification, Done is set only by
// a verifier that never held the task, on a complete, cited Done-when, and
// only while those stay true under the current policy.
func TestDoneNeedsAnIndependentVerifierWhenThePolicySaysSoAndStaysChecked(t *testing.T) {
	f := newFleet(t, map[string][]string{
		"plan@casey": {RolePlanner}, "w1@casey": {RoleWorker, RoleVerifier},
		"v1@casey": {RoleVerifier},
	})
	p := f.strict(t)
	r, A := f.r, f.agents
	fid := mustAppend(t, r, A["plan@casey"], Event{Kind: KindFile, Task: "t1",
		Sections: map[string]string{"spec": "s", "done-when": "- [ ] p95 under 1s\n- [ ] no new flags"}}, 100)
	r.MakeReady(p, A["plan@casey"], "t1", "", 0, 101)
	l, _ := r.Claim(A["w1@casey"], "t1", 600, 102, p)
	read := func() *State {
		st, _, err := NewReader(r, p).Read()
		if err != nil {
			t.Fatal(err)
		}
		return st
	}

	// While held: refused, with every reason at once.
	err := r.Verify(A["v1@casey"], "t1", read(), 103, p)
	if !errors.Is(err, ErrNotVerifiable) || !strings.Contains(err.Error(), "held") || strings.Count(err.Error(), "not ticked") != 2 {
		t.Fatalf("held, unticked: %v", err)
	}
	// The worker ticks with citations and releases.
	mustAppend(t, r, A["w1@casey"], Event{Kind: KindPatch, Task: "t1", Section: "done-when", Base: fid, Fence: l.Epoch,
		Text: "- [x] p95 under 1s · run:ttft-baseline-812\n- [x] no new flags · check:flag-diff@abc123"}, 104)
	if err := r.Release(A["w1@casey"], "t1", "done; branch w1/t1 has it", 105, p); err != nil {
		t.Fatal(err)
	}
	// The worker cannot verify its own task even though it holds the role.
	if err := r.Verify(A["w1@casey"], "t1", read(), 106, p); err == nil || !strings.Contains(err.Error(), "cannot verify") {
		t.Fatalf("worker verified its own task: %v", err)
	}
	if err := r.Verify(A["v1@casey"], "t1", read(), 107, p); err != nil {
		t.Fatal(err)
	}
	st := read()
	if st.Tasks["t1"].Done == nil || st.Tasks["t1"].Done.By != "v1@casey" {
		t.Fatalf("not done: %q", st.Tasks["t1"].NotDone)
	}
	// Revoking the verifier role undoes Done on the next read, with no
	// re-verification of any signature.
	doc := p.Doc
	doc.Agents = copyAgents(p.Doc.Agents)
	d := doc.Agents["v1@casey"]
	d.Roles = []string{RoleWorker}
	doc.Agents["v1@casey"] = d
	if _, err := r.WritePolicy(f.people["casey"], doc, f.roots, 108); err != nil {
		t.Fatal(err)
	}
	p2 := f.policy(t)
	st2, _, _ := NewReader(r, p2).Read()
	if st2.Tasks["t1"].Done != nil || !strings.Contains(st2.Tasks["t1"].NotDone, "verifier role") {
		t.Fatalf("revoked verifier still counts: %+v", st2.Tasks["t1"])
	}
}

// Editing Done-when after verification undoes Done.
func TestEditAfterVerificationUndoesDone(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@casey": {RolePlanner}, "v1@casey": {RoleVerifier}})
	p := f.policy(t)
	r, A := f.r, f.agents
	mustAppend(t, r, A["plan@casey"], Event{Kind: KindFile, Task: "t1",
		Sections: map[string]string{"done-when": "- [x] shipped · pr:12"}}, 100)
	st, _, _ := NewReader(r, p).Read()
	if err := r.Verify(A["v1@casey"], "t1", st, 101, p); err != nil {
		t.Fatal(err)
	}
	cur := st.Tasks["t1"].Sections["done-when"].Current.ID
	mustAppend(t, r, A["plan@casey"], Event{Kind: KindPatch, Task: "t1", Section: "done-when", Base: cur,
		Text: "- [x] shipped · pr:12\n- [ ] and documented"}, 102)
	st, _, _ = NewReader(r, p).Read()
	if st.Tasks["t1"].Done != nil || !strings.Contains(st.Tasks["t1"].NotDone, "changed after") {
		t.Fatalf("edited done-when still done: %+v", st.Tasks["t1"])
	}
}

// A retired agent's events before its retirement stand; later ones do not.
func TestRetiredAgentsLaterEventsDoNotCount(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@casey": {RolePlanner}, "w1@casey": {RoleWorker}})
	p := f.policy(t)
	r, A := f.r, f.agents
	mustAppend(t, r, A["plan@casey"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, r, A["w1@casey"], Event{Kind: KindEvidence, Task: "t1", Text: "before"}, 110)
	mustAppend(t, r, A["w1@casey"], Event{Kind: KindEvidence, Task: "t1", Text: "after"}, 130)
	doc := p.Doc
	doc.Agents = copyAgents(p.Doc.Agents)
	d := doc.Agents["w1@casey"]
	d.RetiredAt = 120
	doc.Agents["w1@casey"] = d
	r.WritePolicy(f.people["casey"], doc, f.roots, 125)
	st, _, _ := NewReader(r, f.policy(t)).Read()
	ev := st.Tasks["t1"].Evidence
	if len(ev) != 1 || ev[0].Text != "before" {
		t.Fatalf("evidence %+v", ev)
	}
}

func copyAgents(m map[string]Delegation) map[string]Delegation {
	out := map[string]Delegation{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }

// A personal agent acts at its person's level and no lower: a policy that
// gives it a task role is refused, and without one its claim, patch and
// verify are refused or dropped like any agent's without the role.
func TestPersonalAgentCannotClaimPatchOrVerify(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@casey": {RolePlanner}, "idle@casey": {}})
	p := f.policy(t)
	phone := newSigner("phone@casey")
	doc := p.Doc
	doc.Agents = copyAgents(p.Doc.Agents)
	doc.Agents["phone@casey"] = Delegation{Key: pubOf(phone), Roles: []string{RoleWorker}, Personal: true}
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 20); err == nil || !strings.Contains(err.Error(), "personal agent") {
		t.Fatalf("a personal agent was given a worker role: %v", err)
	}
	doc.Agents["phone@casey"] = Delegation{Key: pubOf(phone), Personal: true}
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 21); err != nil {
		t.Fatal(err)
	}
	// Marking an agent personal is a change to it, which only its person may make.
	flip := doc
	flip.Agents = copyAgents(doc.Agents)
	d := flip.Agents["idle@casey"] // no roles, so only the flag differs
	d.Personal = true
	flip.Agents["idle@casey"] = d
	if _, err := f.r.WritePolicy(f.people["alex"], flip, f.roots, 22); err == nil {
		t.Fatal("alex marked casey's agent personal")
	}
	pol := f.policy(t)
	planner := f.agents["plan@casey"]
	mustAppend(t, f.r, planner, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "x", "done-when": "y"}}, 100)
	if err := f.r.MakeReady(pol, planner, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Claim(phone, "t1", 60, 101, pol); !errors.Is(err, ErrRole) {
		t.Fatalf("a personal agent claimed: %v", err)
	}
	mustAppend(t, f.r, phone, Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Text: "rewritten from a phone"}, 102)
	st := stateOf(t, f.r, pol)
	if got := st.Tasks["t1"].Sections["spec"].Current.Text; got != "x" {
		t.Fatalf("a personal agent's patch landed: spec %q", got)
	}
	if err := f.r.Verify(phone, "t1", st, 103, pol); err == nil || !strings.Contains(err.Error(), "phone@casey is neither a worker nor a verifier") {
		t.Fatalf("a personal agent verified: %v", err)
	}
}

// A person's personal agent sets objectives on the person's behalf, its
// versions reading <agent>@<person>; a task agent cannot, an expired
// personal delegation stops counting, and a personal agent whose person
// leaves the policy stops counting with them.
func TestPersonalAgentWritesObjectivesForItsPerson(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@casey": {RolePlanner}})
	p := f.policy(t)
	desk := newSigner("desk@casey")
	doc := p.Doc
	doc.Agents = copyAgents(p.Doc.Agents)
	doc.Agents["desk@casey"] = Delegation{Key: pubOf(desk), Personal: true, Expires: 1000}
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	pol := f.policy(t)
	if _, err := f.r.WriteObjective(desk, "ship", Objective{V: 1, Title: "Ship it", Budget: 5}, pol, 100); err != nil {
		t.Fatalf("personal agent could not set an objective: %v", err)
	}
	if objs, _ := f.r.Objectives(pol); objs["ship"].Title != "Ship it" {
		t.Fatalf("the personal agent's objective did not count: %+v", objs)
	}
	if _, err := f.r.WriteObjective(f.agents["plan@casey"], "ship", Objective{V: 1, Title: "Planner's"}, pol, 101); err == nil {
		t.Fatal("a planner moved an objective's budget")
	}
	if _, err := f.r.WriteObjective(desk, "late", Objective{V: 1, Title: "After expiry"}, pol, 2000); err == nil {
		t.Fatal("an expired personal delegation wrote an objective")
	}
	gone := pol.Doc
	gone.People = map[string]string{}
	for k, v := range pol.Doc.People {
		if k != "casey" {
			gone.People[k] = v
		}
	}
	gone.Agents = map[string]Delegation{}
	for k, v := range pol.Doc.Agents {
		if Principal(k) != "casey" {
			gone.Agents[k] = v
		}
	}
	if _, err := f.r.WritePolicy(f.people["casey"], gone, f.roots, 30); err != nil {
		t.Fatalf("casey could not leave the policy: %v", err)
	}
	if objs, _ := f.r.Objectives(f.policy(t)); objs["ship"].Title != "" {
		t.Fatal("an objective signed by a departed person's agent still counts")
	}
}

// By default the worker that did the work marks it Done itself, ending its
// own claim, on the same complete and cited Done-when; nobody marks Done a
// task someone else holds. Turning independent verification on later
// undoes that Done on the next read.
func TestTheWorkerMarksItsOwnWorkDoneUnlessThePolicyRequiresAVerifier(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@casey": {RolePlanner}, "w1@casey": {RoleWorker}, "w2@casey": {RoleWorker}})
	p := f.policy(t)
	r, A := f.r, f.agents
	fid := mustAppend(t, r, A["plan@casey"], Event{Kind: KindFile, Task: "t1",
		Sections: map[string]string{"spec": "s", "done-when": "- [ ] shipped"}}, 100)
	if err := r.MakeReady(p, A["plan@casey"], "t1", "", 0, 101); err != nil {
		t.Fatal(err)
	}
	l, err := r.Claim(A["w1@casey"], "t1", 600, 102, p)
	if err != nil {
		t.Fatal(err)
	}
	read := func(p *Policy) *State { return stateOf(t, r, p) }
	if err := r.Verify(A["w1@casey"], "t1", read(p), 103, p); err == nil || !strings.Contains(err.Error(), "not ticked") {
		t.Fatalf("marked Done with an unticked Done-when: %v", err)
	}
	mustAppend(t, r, A["w1@casey"], Event{Kind: KindPatch, Task: "t1", Section: "done-when", Base: fid, Fence: l.Epoch,
		Text: "- [x] shipped · pr:12"}, 104)
	if err := r.Verify(A["w2@casey"], "t1", read(p), 105, p); err == nil || !strings.Contains(err.Error(), "held by w1@casey") {
		t.Fatalf("w2 marked w1's held task Done: %v", err)
	}
	if err := r.Verify(A["w1@casey"], "t1", read(p), 106, p); err != nil {
		t.Fatal(err)
	}
	if r.resolve(ClaimPrefix+"t1") != "" {
		t.Fatal("the claim outlived Done")
	}
	if st := read(p); st.Tasks["t1"].Done == nil || st.Tasks["t1"].Done.By != "w1@casey" {
		t.Fatalf("not done: %q", st.Tasks["t1"].NotDone)
	}
	doc := p.Doc
	doc.Agents = copyAgents(p.Doc.Agents)
	d := doc.Agents["w1@casey"]
	d.Roles = []string{RolePlanner}
	doc.Agents["w1@casey"] = d
	if _, err := r.WritePolicy(f.people["casey"], doc, f.roots, 107); err != nil {
		t.Fatal(err)
	}
	if st := read(f.policy(t)); st.Tasks["t1"].Done != nil || !strings.Contains(st.Tasks["t1"].NotDone, "neither") {
		t.Fatalf("Done by an agent that lost its worker role still counts: %+v", st.Tasks["t1"])
	}
	doc.Agents["w1@casey"] = Delegation{Key: d.Key, Roles: []string{RoleWorker}}
	if _, err := r.WritePolicy(f.people["casey"], doc, f.roots, 108); err != nil {
		t.Fatal(err)
	}
	// Turning independent verification on keeps the Done marked under the
	// rule then in force; it judges only what is marked after.
	strict := f.strict(t)
	if st := read(strict); st.Tasks["t1"].Done == nil {
		t.Fatalf("turning independent verification on reopened a Done marked before it: %q", st.Tasks["t1"].NotDone)
	}
	if len(strict.Doc.IndependentKept) != 1 {
		t.Fatalf("kept: %v, want t1's marker", strict.Doc.IndependentKept)
	}
	// Off again clears the list; on again keeps it again.
	doc = strict.Doc
	doc.IndependentVerify = false
	if _, err := r.WritePolicy(f.people["casey"], doc, f.roots, 120); err != nil {
		t.Fatal(err)
	}
	if k := f.policy(t).Doc.IndependentKept; len(k) != 0 {
		t.Fatalf("off kept a list: %v", k)
	}
	if st := read(f.strict(t)); st.Tasks["t1"].Done == nil {
		t.Fatalf("a second turn-on reopened it: %q", st.Tasks["t1"].NotDone)
	}
}

// A person answers their fleet's questions through their personal agent,
// which holds no task role; a retired agent's answer stops counting.
func TestAPersonalAgentAsksAndAnswersQuestions(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@casey": {RolePlanner}, "w1@casey": {RoleWorker}})
	doc := f.policy(t).Doc
	doc.Agents = copyAgents(doc.Agents)
	desk := newSigner("desk@casey")
	doc.Agents["desk@casey"] = Delegation{Key: pubOf(desk), Personal: true}
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	p := f.policy(t)
	mustAppend(t, f.r, f.agents["plan@casey"], Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, f.r, f.agents["w1@casey"], Event{Kind: KindAsk, Task: "t1", Text: "Which region?", To: "casey"}, 101)
	mustAppend(t, f.r, desk, Event{Kind: KindAnswer, Task: "t1", Answers: "Q1", Text: "us-east"}, 102)
	mustAppend(t, f.r, desk, Event{Kind: KindAsk, Task: "t1", Text: "And the budget?"}, 103)
	mustAppend(t, f.r, desk, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "rewritten"}, 104)
	st := stateOf(t, f.r, p)
	qs := st.Tasks["t1"].Questions
	if len(qs) != 2 || qs[0].Answer == nil || qs[0].Answer.By != "desk@casey" {
		t.Fatalf("the personal agent's ask and answer did not land: %+v; orphans %v", qs, st.Orphans)
	}
	if st.Tasks["t1"].Sections["spec"].Current.Text != "s" {
		t.Fatal("a personal agent's patch landed: answering opened task writes to it")
	}
	d := doc.Agents["desk@casey"]
	d.RetiredAt = 101
	doc.Agents["desk@casey"] = d
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 105); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(t, f.r, f.policy(t)); st.Tasks["t1"].Questions[0].Answer != nil {
		t.Fatal("a retired agent's answer still counts")
	}
}

// A person's own agent steers the work as the person would: it files,
// moves a status, sets fields and cancels, and takes an exit only a person
// may take. It still never claims, patches or verifies, and the personal
// role cannot be granted to a task agent.
func TestAPersonalAgentSteersTheWork(t *testing.T) {
	f := newFleet(t, map[string][]string{"w1@casey": {RoleWorker, RolePlanner}})
	doc := f.policy(t).Doc
	doc.Agents = copyAgents(doc.Agents)
	desk := newSigner("desk@casey")
	doc.Agents["desk@casey"] = Delegation{Key: pubOf(desk), Personal: true}
	doc.Statuses = []StatusDef{
		{Name: "Triage", Stage: StageOpen, On: map[string]Transition{
			"ACCEPT": {Target: "Todo", Roles: []string{RolePersonal}},
			"CANCEL": {Target: "Canceled", Roles: []string{RolePersonal}}}},
		{Name: "Todo", Stage: StageOpen, On: map[string]Transition{"CANCEL": {Target: "Canceled", Roles: []string{RolePersonal}}}},
		{Name: "Done", Stage: StageDone},
		{Name: "Canceled", Stage: StageClosed, Outcome: "wontdo"},
	}
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 20); err != nil {
		t.Fatal(err)
	}
	p := f.policy(t)
	w := f.agents["w1@casey"]
	mustAppend(t, f.r, desk, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "from my phone"}}, 100)
	mustAppend(t, f.r, w, Event{Kind: KindFile, Task: "t2", Sections: map[string]string{"spec": "s"}}, 100)
	mustAppend(t, f.r, desk, Event{Kind: KindStatus, Task: "t1", Status: "Todo"}, 101)
	mustAppend(t, f.r, desk, Event{Kind: KindFields, Task: "t1", Set: map[string]string{"priority": "urgent"}}, 102)
	if err := f.r.Close(w, "t2", "wontdo", "not needed", p, 103); err == nil {
		t.Fatal("a planner took the person's CANCEL exit")
	}
	if err := f.r.Close(desk, "t1", "wontdo", "changed my mind", p, 104); err != nil {
		t.Fatal(err)
	}
	st := stateOf(t, f.r, p)
	t1, t2 := st.Tasks["t1"], st.Tasks["t2"]
	if t1 == nil || t1.Status != "Todo" || t1.Fields["priority"] != "urgent" || t1.Closed == nil || t1.FiledBy != "desk@casey" {
		t.Fatalf("the desk's steering did not land: %+v; orphans %v", t1, st.Orphans)
	}
	defs := StatusesOf(p)
	if err := CheckMove(defs, CurrentStatus(defs, t2), Named("Todo"), canFor(p, "w1@casey", 101)); err == nil {
		t.Fatal("a task agent may take the person's ACCEPT exit")
	}
	if err := CheckMove(defs, CurrentStatus(defs, t2), Named("Todo"), canFor(p, "desk@casey", 101)); err != nil {
		t.Fatalf("the person's agent may not take ACCEPT: %v", err)
	}
	doc = f.policy(t).Doc
	doc.Agents = copyAgents(doc.Agents)
	d := doc.Agents["w1@casey"]
	d.Roles = []string{RolePersonal}
	doc.Agents["w1@casey"] = d
	if _, err := f.r.WritePolicy(f.people["casey"], doc, f.roots, 105); err == nil {
		t.Fatal("the personal role was granted to a task agent")
	}
}

// A person may remove another, but the removed id stays retired with its
// key: re-adding it under someone else's key is refused, in one version or
// two, and it comes back only with the key it had.
func TestARemovedPersonReturnsOnlyWithTheirOwnKey(t *testing.T) {
	f := newFleet(t, map[string][]string{"w1@alex": {RoleWorker}})
	alex, casey := f.people["alex"], f.people["casey"]
	cur := func() PolicyDoc { return f.policy(t).Doc }
	without := cur()
	without.People = map[string]string{"alex": pubOf(alex)}
	if _, err := f.r.WritePolicy(alex, without, f.roots, 20); err != nil {
		t.Fatalf("alex could not remove casey: %v", err)
	}
	if got := cur().Retired["casey"]; got != pubOf(casey) {
		t.Fatalf("casey not retired with their key: %q", got)
	}
	hijack := cur()
	hijack.People = map[string]string{"alex": pubOf(alex), "casey": pubOf(alex)}
	if _, err := f.r.WritePolicy(alex, hijack, f.roots, 21); err == nil {
		t.Fatal("alex re-added casey under alex's key")
	}
	// Written by hand, a version cannot drop the retired list or skip it.
	prev := cur()
	dropped := prev
	dropped.Retired = nil
	if err := checkTransition(&prev, dropped, "alex", alex.Key.Public().(ed25519.PublicKey), f.roots); err == nil {
		t.Fatal("a version dropped a retired person")
	}
	back := cur()
	back.People = map[string]string{"alex": pubOf(alex), "casey": pubOf(casey)}
	if _, err := f.r.WritePolicy(alex, back, f.roots, 22); err != nil {
		t.Fatalf("casey could not come back with their own key: %v", err)
	}
	if d := cur(); len(d.Retired) != 0 || d.People["casey"] != pubOf(casey) {
		t.Fatalf("after return: %+v", d)
	}
	returned := cur()
	unretired := cur()
	unretired.People = map[string]string{"alex": pubOf(alex)}
	if err := checkTransition(&returned, unretired, "alex", alex.Key.Public().(ed25519.PublicKey), f.roots); err == nil {
		t.Fatal("a version removed casey without retiring them")
	}
}

// Turning independent verification on keeps exactly the Dones it would
// otherwise stop counting: one a worker-verifier marked on its own task,
// and one a worker without the verifier role marked on another's, are
// kept; one an independent verifier marked needs no keeping and is not
// listed. A self-marked Done after the turn-on does not count.
func TestTurningIndependentVerificationOnKeepsOnlyTheSelfMarkedDones(t *testing.T) {
	f := newFleet(t, map[string][]string{"plan@casey": {RolePlanner}, "w1@casey": {RoleWorker, RoleVerifier}, "w2@casey": {RoleWorker}, "v1@casey": {RoleVerifier}})
	p := f.policy(t)
	r, A := f.r, f.agents
	build := func(task string, at int64) {
		t.Helper()
		fid := mustAppend(t, r, A["plan@casey"], Event{Kind: KindFile, Task: task,
			Sections: map[string]string{"spec": "s", "done-when": "- [ ] shipped"}}, at)
		if err := r.MakeReady(p, A["plan@casey"], task, "", 0, at+1); err != nil {
			t.Fatal(err)
		}
		l, err := r.Claim(A["w1@casey"], task, 600, at+2, p)
		if err != nil {
			t.Fatal(err)
		}
		mustAppend(t, r, A["w1@casey"], Event{Kind: KindPatch, Task: task, Section: "done-when", Base: fid, Fence: l.Epoch,
			Text: "- [x] shipped · pr:12"}, at+3)
	}
	build("self", 100)
	if err := r.Verify(A["w1@casey"], "self", stateOf(t, r, p), 104, p); err != nil {
		t.Fatal(err)
	}
	build("checked", 110)
	if err := r.Release(A["w1@casey"], "checked", "built", 114, p); err != nil {
		t.Fatal(err)
	}
	if err := r.Verify(A["v1@casey"], "checked", stateOf(t, r, p), 115, p); err != nil {
		t.Fatal(err)
	}
	build("byworker", 116)
	if err := r.Release(A["w1@casey"], "byworker", "built", 119, p); err != nil {
		t.Fatal(err)
	}
	if err := r.Verify(A["w2@casey"], "byworker", stateOf(t, r, p), 119, p); err != nil {
		t.Fatal(err)
	}
	build("later", 120)
	strict := f.strict(t)
	st := stateOf(t, r, strict)
	want := []string{st.Tasks["self"].Done.ID, st.Tasks["byworker"].Done.ID}
	sort.Strings(want)
	if strings.Join(strict.Doc.IndependentKept, ",") != strings.Join(want, ",") {
		t.Fatalf("kept %v, want %v", strict.Doc.IndependentKept, want)
	}
	if st.Tasks["checked"].Done == nil {
		t.Fatalf("the independent verdict stopped counting: %q", st.Tasks["checked"].NotDone)
	}
	if err := r.Verify(A["w1@casey"], "later", st, 130, strict); err == nil || !strings.Contains(err.Error(), "cannot verify") {
		t.Fatalf("the worker verified its own task after the turn-on: %v", err)
	}
}
