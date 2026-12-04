package mcpserver

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// The pulse's "for you" block names what other agents addressed to the
// reader: a comment that mentions it, an open question to it (a defective
// check included), and an open task assigned to it. A mention or question
// for someone else, one the reader wrote, an answered question and another
// agent's assignment stay out.
func TestThePulseNamesWhatIsAddressedToTheReaderAndNothingElse(t *testing.T) {
	f := newFixture(t, "t1", "t2")
	clock := int64(500)
	write := func(s kernel.Signer, e kernel.Event) {
		t.Helper()
		e.V = 1
		clock++
		if _, err := f.repo.Append(s, 0, e, clock); err != nil {
			t.Fatal(err)
		}
	}
	p, w := f.planner, f.worker
	write(p, kernel.Event{Kind: kernel.KindComment, Task: "t1", Text: "w1, the cache key moved", Mentions: []string{"w1"}})
	write(p, kernel.Event{Kind: kernel.KindComment, Task: "t1", Text: "w2, look at the index", Mentions: []string{"w2"}})
	write(w, kernel.Event{Kind: kernel.KindComment, Task: "t1", Text: "note to self", Mentions: []string{"w1"}})
	write(p, kernel.Event{Kind: kernel.KindAsk, Task: "t1", Text: "which region does the cache live in?", To: "w1"})
	write(p, kernel.Event{Kind: kernel.KindAsk, Task: "t1", Text: "who owns the index?", To: "w2"})
	write(p, kernel.Event{Kind: kernel.KindAsk, Task: "t2", Text: "already settled?", To: "w1"})
	write(w, kernel.Event{Kind: kernel.KindAnswer, Task: "t2", Answers: "Q1", Text: "yes"})
	write(p, kernel.Event{Kind: kernel.KindFields, Task: "t1", Set: map[string]string{"assignee": "w1"}})
	write(p, kernel.Event{Kind: kernel.KindFields, Task: "t2", Set: map[string]string{"assignee": "w2"}})
	cs, _ := connect(t, f)
	got := body(call(t, cs, "tafereel_pulse", nil))
	for _, want := range []string{"for you (3):", "planner mentioned w1 on do t1", "the cache key moved",
		"Q1 on do t1: planner asks which region", "do t1: you are its assignee"} {
		if !strings.Contains(got, want) {
			t.Errorf("pulse lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"look at the index", "note to self", "who owns the index", "already settled", "do t2: you are"} {
		if strings.Contains(got, not) {
			t.Errorf("pulse shows %q, which is not for w1:\n%s", not, got)
		}
	}
}

// A mention shows in the mentioned agent's next pulse and not in the one
// after, while a new mention on a later pulse shows then.
func TestAMentionShowsInTheMentionedAgentsPulseOnce(t *testing.T) {
	f := newFixture(t, "t1")
	at := int64(1000)
	f.now = func() int64 { return at }
	mention := func(text string) {
		t.Helper()
		e := kernel.Event{V: 1, Kind: kernel.KindComment, Task: "t1", Text: text, Mentions: []string{"w1"}}
		if _, err := f.repo.Append(f.planner, 0, e, at); err != nil {
			t.Fatal(err)
		}
	}
	mention("first look")
	cs, _ := connect(t, f)
	if got := body(call(t, cs, "tafereel_pulse", nil)); !strings.Contains(got, "first look") {
		t.Fatalf("first pulse lacks the mention:\n%s", got)
	}
	at += 10
	if got := body(call(t, cs, "tafereel_pulse", nil)); strings.Contains(got, "first look") {
		t.Fatalf("the mention showed twice:\n%s", got)
	}
	at += 10
	mention("second look")
	got := body(call(t, cs, "tafereel_pulse", nil))
	if !strings.Contains(got, "second look") || strings.Contains(got, "first look") {
		t.Fatalf("third pulse:\n%s", got)
	}
}

// A worker's defective check goes to the task's filer and shows in the
// filer's inbox saying verify waits on it, not in the worker's own.
func TestADefectiveCheckReachesTheFilersInbox(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	if r := call(t, cs, "tafereel_question", map[string]any{"task": "t1", "text": "nothing here can show it", "check": 1}); r.IsError {
		t.Fatal(body(r))
	}
	st, _, err := kernel.NewReader(f.repo, f.keys).Read()
	if err != nil {
		t.Fatal(err)
	}
	items, _, _ := view.Inbox(st, f.planner.Agent, "", 0, nil)
	if len(items) != 1 || !strings.Contains(items[0].Line, "w1 calls a done-when check defective (t1 works), verify waits on your answer") {
		t.Fatalf("the filer's inbox: %+v", items)
	}
	if mine, _, _ := view.Inbox(st, f.worker.Agent, "", 0, nil); len(mine) != 0 {
		t.Fatalf("the asker's own inbox: %+v", mine)
	}
}

// roleAuth is a policy by table: the agents' keys, and each one's roles;
// "*" holds every role.
type roleAuth struct {
	kernel.Keys
	roles map[string][]string
}

func (a roleAuth) Can(agent, role string, _ int64) bool {
	for _, r := range a.roles[agent] {
		if r == role || r == "*" {
			return true
		}
	}
	return false
}

// A server that is not in personal mode, signing as an agent the policy
// gives the personal role, shows its person's items in the pulse, as the CLI
// does; a worker of the same person sees none of them.
func TestAPersonalAgentsPulseShowsWhatWaitsOnItsPersonOverMCP(t *testing.T) {
	f := newFixture(t, "t1")
	desk, w := signer("desk@pat"), signer("w@pat")
	for _, s := range []kernel.Signer{desk, w} {
		f.keys[s.Agent] = s.Key.Public().(ed25519.PublicKey)
	}
	f.auth = roleAuth{f.keys, map[string][]string{"planner": {"*"}, "w1": {"*"}, "desk@pat": {kernel.RolePersonal, kernel.RoleAnyPersonal}, "w@pat": {kernel.RoleWorker}}}
	e := kernel.Event{V: 1, Kind: kernel.KindFields, Task: "t1", Set: map[string]string{"assignee": "pat"}}
	if _, err := f.repo.Append(f.planner, 0, e, 600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		agent kernel.Signer
		want  bool
	}{{desk, true}, {w, false}} {
		agent, want := c.agent, c.want
		f.worker = agent
		cs, _ := connect(t, f)
		if got := body(call(t, cs, "tafereel_pulse", nil)); strings.Contains(got, "you are its assignee") != want {
			t.Errorf("%s's pulse, want pat's assignment %v:\n%s", agent.Agent, want, got)
		}
	}
}
