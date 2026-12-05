package view

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A person's pulse lists, per objective, what waits on them, what is stuck,
// what is in progress and by whom, and what shipped lately; agent
// bookkeeping is one count line, never a line per agent or task moved.
func TestAPersonsPulseListsPerObjectiveShippedInProgressStuckAndWaitingOnYou(t *testing.T) {
	now := day0 + 30*86400
	task := func(id, obj string) *kernel.Task {
		return &kernel.Task{ID: id, Key: id, Objective: obj,
			Sections: map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: "title of " + id}}}}
	}
	shipped := task("shipped", "p")
	shipped.Done = &kernel.Verdict{By: "review@casey", At: now - 86400}
	old := task("old-ship", "p")
	old.Done = &kernel.Verdict{By: "review@casey", At: now - 30*86400}
	doing := task("doing", "p")
	expired := task("expired", "p")
	gaveBack := task("gave-back", "q")
	gaveBack.Handoffs = []kernel.Entry{{By: "w1@casey", At: now - 100, Text: "needs a key", Reason: "needs-access"}}
	plainRelease := task("plain", "q")
	plainRelease.Handoffs = []kernel.Entry{{By: "w1@casey", At: now - 100, Text: "stopping here"}}
	asked := task("asked", "q")
	asked.Questions = []kernel.Question{
		{N: 1, By: "w1@casey", To: "casey", Text: "which region?"},
		{N: 2, By: "w1@casey", To: "avery", Text: "not for casey"},
		{N: 3, By: "w1@casey", To: "casey", Text: "already answered", Answer: &kernel.Entry{By: "casey"}},
	}
	held := task("held", "q")
	held.Holds = []kernel.Entry{{By: "casey", Text: "wait for legal"}}
	st := openState(shipped, old, doing, expired, gaveBack, plainRelease, asked, held)
	st.Decisions = []kernel.Decision{{Objective: "r", Kind: "budget", Why: "spent 90 of 100"}, {Objective: "r", Owner: "avery", Kind: "budget", Why: "owned by avery"}}
	leases := map[string]*kernel.Lease{
		"doing":   {State: "claimed", Holder: "w2@casey", Expires: now + 600, Doing: "writing the migration"},
		"expired": {State: "claimed", Holder: "w3@casey", Expires: now - 600},
	}
	r := PersonPulse(PersonIn{State: st, Person: "casey", Now: now,
		Objectives: map[string]kernel.Objective{"p": {Title: "Ship the cache"}},
		Claimed:    map[string]bool{"doing": true, "expired": true},
		Lease:      func(id string) *kernel.Lease { return leases[id] },
		Moved:      189, Agents: 4}, PersonPulseMax)
	got := r.Text
	for _, want := range []string{
		"## q: 1 waiting on you, 2 stuck\n",
		"## Ship the cache: 1 stuck, 1 in progress, 1 shipped\n",
		"## r: 1 waiting on you\n",
		"- waiting on you: decision (budget): spent 90 of 100\n",
		"- waiting on you: Q1 on asked title of asked, from w1@casey: which region?\n",
		"- stuck: gave-back title of gave-back: w1@casey gave it back, needs-access: needs a key\n",
		"- stuck: held title of held: held by casey: wait for legal\n",
		"- stuck: expired title of expired: w3@casey's lease ran out",
		"- in progress: doing title of doing: w2@casey, writing the migration\n",
		"- shipped: shipped title of shipped (verified by review@casey",
		"agent bookkeeping: 189 task(s) moved, new events from 4 agent(s)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("a person's pulse lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"not for casey", "already answered", "owned by avery", "old-ship", "plain title", "new events from: ", "->"} {
		if strings.Contains(got, not) {
			t.Errorf("a person's pulse shows %q:\n%s", not, got)
		}
	}
	if strings.Index(got, "## q:") > strings.Index(got, "## Ship the cache:") {
		t.Errorf("an objective with something waiting on the person is not ahead of one without:\n%s", got)
	}
	if again := PersonPulse(PersonIn{State: st, Person: "casey", Now: now,
		Objectives: map[string]kernel.Objective{"p": {Title: "Ship the cache"}},
		Claimed:    map[string]bool{"doing": true, "expired": true},
		Lease:      func(id string) *kernel.Lease { return leases[id] },
		Moved:      189, Agents: 4}, PersonPulseMax); again.Text != got {
		t.Errorf("the same state read twice differs")
	}
}

// When the cap cuts, what shipped goes before what waits on the person.
func TestACutPersonsPulseKeepsWhatWaitsOnThePerson(t *testing.T) {
	now := day0 + 30*86400
	var ts []*kernel.Task
	for i := range 40 {
		s := &kernel.Task{ID: "s" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Objective: "p",
			Sections: map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: strings.Repeat("long shipped title ", 4)}}},
			Done:     &kernel.Verdict{By: "review@casey", At: now - 100}}
		ts = append(ts, s)
	}
	ask := &kernel.Task{ID: "zz-ask", Objective: "p", Questions: []kernel.Question{{N: 1, By: "w@casey", To: "casey", Text: "the one ask"}}}
	ts = append(ts, ask)
	r := PersonPulse(PersonIn{State: openState(ts...), Person: "casey", Now: now}, PersonPulseMax)
	if !strings.Contains(r.Text, "the one ask") || !strings.Contains(r.Text, "shipped: ") || len(r.Text) > PersonPulseMax {
		t.Fatalf("a cut pulse (%d bytes) lost the ask or cut nothing:\n%s", len(r.Text), r.Text)
	}
}

// After the first look, shipped counts only what was verified since the
// last one.
func TestAPersonsPulseShowsWhatShippedSinceTheirLastLook(t *testing.T) {
	now := day0 + 30*86400
	before := &kernel.Task{ID: "before", Objective: "p", Done: &kernel.Verdict{By: "review@casey", At: now - 3600}}
	after := &kernel.Task{ID: "after", Objective: "p", Done: &kernel.Verdict{By: "review@casey", At: now - 60}}
	got := PersonPulse(PersonIn{State: openState(before, after), Person: "casey", Now: now, Since: now - 600}, PersonPulseMax).Text
	if !strings.Contains(got, "shipped: after") || strings.Contains(got, "shipped: before") || !strings.Contains(got, "since your last look") {
		t.Fatalf("a pulse since a look 10 minutes ago:\n%s", got)
	}
}

// A person's pulse lists their open questions and decisions itself, so the
// inbox lines under it leave them out; a mention still shows.
func TestAPersonsInboxLeavesOutWhatTheirPulseLists(t *testing.T) {
	st := openState(&kernel.Task{ID: "t", Objective: "p",
		Questions: []kernel.Question{{N: 1, ID: "q1", By: "w@casey", At: day0, To: "casey", Text: "which region?"}},
		Comments:  []kernel.Comment{{ID: "c1", By: "w@casey", At: day0, Text: "see this", Mentions: []string{"casey"}}}})
	st.Decisions = []kernel.Decision{{Objective: "p", Kind: "budget", Why: "spent 90 of 100"}}
	s, err := OpenStore(t.TempDir(), "connector@casey")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.PersonInboxFor(st, "connector@casey", "casey", day0+60)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "which region?") || strings.Contains(got, "spent 90") || !strings.Contains(got, "see this") {
		t.Fatalf("a person's inbox:\n%s", got)
	}
	if agent, _ := OpenStore(t.TempDir(), "w2@casey"); true {
		got, _ := agent.InboxFor(st, "w2@casey", "casey", day0+60)
		if !strings.Contains(got, "which region?") {
			t.Fatalf("an agent's inbox for the same person lost the question:\n%s", got)
		}
	}
}
