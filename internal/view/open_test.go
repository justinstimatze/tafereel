package view

import (
	"crypto/ed25519"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

const day0 = int64(1795000000)

func openTask(id string, last, ttl int64, doneWhen string, qs ...kernel.Question) *kernel.Task {
	t := &kernel.Task{ID: id, Objective: "p", LastAt: last, TTL: ttl, Questions: qs,
		Sections: map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: "title of " + id}}}}
	if doneWhen != "" {
		t.Sections["done-when"] = &kernel.Section{Current: kernel.Version{Text: doneWhen}}
	}
	return t
}

func openState(ts ...*kernel.Task) *kernel.State {
	st := &kernel.State{Tasks: map[string]*kernel.Task{}}
	for _, t := range ts {
		st.Tasks[t.ID] = t
	}
	return st
}

func onlyPerson(agent string, _ int64) bool { return agent == "justin" }

func lines(text string) []string { return strings.Split(strings.TrimSuffix(text, "\n"), "\n") }

func TestOpenListsQuestionsOldestFirstThenTasksByExpiryThenPassedThenOldestActivity(t *testing.T) {
	st := openState(
		openTask("old", day0, 0, "- [ ] not yet"),
		openTask("passed", day0+5*86400, 0, "- [x] it shipped · commit:aaaa"),
		openTask("late", day0+86400, 20*86400, ""),
		openTask("soon", day0+2*86400, 3*86400, ""),
		openTask("asks", day0, 0, "",
			kernel.Question{N: 2, At: day0 + 200, By: "a@justin", To: "justin", Text: "second ask"},
			kernel.Question{N: 1, At: day0 + 100, By: "a@justin", To: "justin", Text: "first ask"},
			kernel.Question{N: 3, At: day0 + 50, By: "a@justin", To: "someone-else", Text: "not for justin"}),
		&kernel.Task{ID: "closed", Objective: "p", Closed: &kernel.Entry{}},
		&kernel.Task{ID: "elsewhere", Objective: "q"},
	)
	got := lines(Open(st, "p", "justin", 10, onlyPerson, day0+30*86400, OpenMax).Text)
	want := []string{
		"tafereel open p for justin: 2 questions, 4 of 4 open tasks",
		"Q1 on asks (asked by a@justin 2026-11-18): first ask",
		"Q2 on asks (asked by a@justin 2026-11-18): second ask",
		"soon · expires 2026-11-23 · title of soon",
		"late · expires 2026-12-09 · title of late",
		"passed · done-when passed · title of passed",
		"old · last 2026-11-18 · title of old",
		strings.TrimSuffix(OpenFooter, "\n"),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestOpenShowsAtMostLooseTasksAndCountsTheRest(t *testing.T) {
	st := openState(openTask("a", day0, 0, ""), openTask("b", day0+1, 0, ""), openTask("c", day0+2, 0, ""))
	got := Open(st, "p", "justin", 2, onlyPerson, day0+30*86400, OpenMax).Text
	if !strings.HasPrefix(got, "tafereel open p for justin: 0 questions, 2 of 3 open tasks\n") || strings.Contains(got, "\nc ·") || !strings.Contains(got, "\nb ·") {
		t.Fatalf("%s", got)
	}
}

// Any agent may answer any question; an ask meant for a person stays on the
// person's list until the person, or their own personal agent, answers it.
func TestAnAskAnsweredByAnotherAgentStaysOpenForThePerson(t *testing.T) {
	st := openState(openTask("t", day0, 0, "",
		kernel.Question{N: 1, At: day0, By: "a@justin", To: "justin", Text: "ship it?", Answer: &kernel.Entry{By: "b@justin", Text: "yes, go"}},
		kernel.Question{N: 2, At: day0, By: "a@justin", To: "justin", Text: "rename it?", Answer: &kernel.Entry{By: "justin", Text: "no"}}))
	got := Open(st, "p", "justin", 3, onlyPerson, day0+30*86400, OpenMax).Text
	if !strings.Contains(got, "Q1 on t (asked by a@justin 2026-11-18): ship it? · answered by b@justin, not justin: yes, go") || strings.Contains(got, "rename it?") {
		t.Fatalf("%s", got)
	}
}

// roles grants each agent exactly the roles listed for it.
type roles map[string][]string

func (r roles) Key(string) (ed25519.PublicKey, bool) { return nil, false }
func (r roles) Can(agent, role string, _ int64) bool { return slices.Contains(r[agent], role) }

func TestOnlyThePersonOrTheirOwnPersonalAgentClosesTheirAsk(t *testing.T) {
	by := PersonAnswers(roles{"desk@justin": {kernel.RolePersonal, kernel.RoleAnyPersonal}, "desk@pat": {kernel.RolePersonal, kernel.RoleAnyPersonal}, "w@justin": {kernel.RoleWorker}}, "justin")
	for agent, want := range map[string]bool{"justin": true, "desk@justin": true, "desk@pat": false, "w@justin": false, "pat": false} {
		if got := by(agent, 0); got != want {
			t.Errorf("%s closes justin's ask: %v, want %v", agent, got, want)
		}
	}
	// An invited member's agent (the connector's) holds only the any-personal
	// role, and still closes its member's ask.
	if !PersonAnswers(roles{"connector@newbie": {kernel.RoleAnyPersonal}}, "newbie")("connector@newbie", 0) {
		t.Error("an invited member's personal agent did not close their ask")
	}
	if PersonAnswers(kernel.Keys{"desk@justin": nil}, "justin")("desk@justin", 0) {
		t.Error("under bare keys, which grant no roles, an agent closed a person's ask")
	}
}

func TestANegativeLooseShowsTheQuestionsAndNoTasks(t *testing.T) {
	st := openState(openTask("a", day0, 0, ""), openTask("q", day0, 0, "", kernel.Question{N: 1, At: day0, To: "justin", Text: "x?"}))
	got := Open(st, "p", "justin", -1, onlyPerson, day0+30*86400, OpenMax).Text
	if !strings.Contains(got, "1 questions, 0 of 1 open tasks") || !strings.Contains(got, "Q1 on q") || strings.Contains(got, "\na ·") {
		t.Fatalf("%s", got)
	}
}

func TestOpenPrintsNothingWhenNothingIsOpen(t *testing.T) {
	st := openState(&kernel.Task{ID: "d", Objective: "p", Done: &kernel.Verdict{}},
		&kernel.Task{ID: "c", Objective: "p", Closed: &kernel.Entry{}}, openTask("other", day0, 0, ""))
	st.Tasks["other"].Objective = "q"
	if got := Open(st, "p", "justin", 3, onlyPerson, day0+30*86400, OpenMax).Text; got != "" {
		t.Fatalf("nothing open printed %q", got)
	}
}

func TestOpenStaysUnderItsCapAndEndsWithTheCloseFooter(t *testing.T) {
	var ts []*kernel.Task
	var qs []kernel.Question
	for i := 0; i < 60; i++ {
		qs = append(qs, kernel.Question{N: i + 1, At: day0 + int64(i), By: "a@justin", To: "justin", Text: strings.Repeat("a long question ", 8)})
	}
	ts = append(ts, openTask("asks", day0, 0, "", qs...))
	got := Open(openState(ts...), "p", "justin", 3, onlyPerson, day0+30*86400, OpenMax).Text
	if len(got) > OpenMax || !strings.HasSuffix(got, OpenFooter) || !strings.Contains(got, "omitted: questions:") {
		t.Fatalf("%d bytes:\n%s", len(got), got)
	}
}

// Closing the task takes an ask off the list as surely as answering it, so a
// task someone else closed under the person's ask stays listed for a week,
// naming who closed it and why.
func TestAnAskWhoseTaskSomeoneElseClosedStaysListedForAWeek(t *testing.T) {
	now := day0 + 30*86400
	q := func() kernel.Question {
		return kernel.Question{N: 1, At: day0, By: "a@justin", To: "justin", Text: "ship it?"}
	}
	closedBy := func(id, by string, at int64, qs ...kernel.Question) *kernel.Task {
		t := openTask(id, at, 0, "", qs...)
		t.Closed = &kernel.Entry{By: by, At: at, Text: "answered via a session: yes"}
		return t
	}
	answered := q()
	answered.Answer = &kernel.Entry{By: "justin", Text: "yes"}
	second, toPat := q(), q()
	second.N, second.Text = 2, "and tag it?"
	toPat.N, toPat.To = 3, "pat"
	done := closedBy("done", "a@justin", now-86400, q())
	done.Done = &kernel.Verdict{By: "v@justin", At: now - 86400}
	st := openState(
		closedBy("recent", "a@justin", now-86400, second, q(), toPat),
		closedBy("mine", "justin", now-86400, q()),
		closedBy("old", "a@justin", now-8*86400, q()),
		closedBy("seen", "a@justin", now-86400, answered),
		done,
	)
	got := Open(st, "p", "justin", 3, onlyPerson, now, OpenMax).Text
	want := "Q1 on recent · closed by a@justin 2026-12-17: answered via a session: yes · asked: ship it?\n" +
		"Q2 on recent · closed by a@justin 2026-12-17: answered via a session: yes · asked: and tag it?\n"
	if !strings.Contains(got, ", 2 closed by others\n") || !strings.Contains(got, want) || strings.Contains(got, "Q3 ") {
		t.Fatalf("want both of justin's asks on recent in order, not pat's:\n%s", got)
	}
	for _, id := range []string{"mine", "old", "seen", "done"} {
		if strings.Contains(got, " on "+id+" ") {
			t.Errorf("%s listed:\n%s", id, got)
		}
	}
}

// An agent the policy gives the personal role reads its person's inbox; a
// worker does not, nor does anyone under bare keys.
func TestPersonOfIsThePersonForTheirPersonalAgentOnly(t *testing.T) {
	a := roles{"desk@pat": {kernel.RolePersonal, kernel.RoleAnyPersonal}, "w@pat": {kernel.RoleWorker}}
	for reader, want := range map[string]string{"pat": "pat", "desk@pat": "pat", "w@pat": ""} {
		if got := PersonOf(a, reader, 1); got != want {
			t.Errorf("PersonOf(%s) = %q, want %q", reader, got, want)
		}
	}
	if got := PersonOf(roles{"connector@newbie": {kernel.RoleAnyPersonal}}, "connector@newbie", 1); got != "newbie" {
		t.Errorf("an invited member's personal agent reads %q's inbox, want newbie's", got)
	}
	if got := PersonOf(kernel.Keys{}, "desk@pat", 1); got != "" {
		t.Errorf("under bare keys PersonOf(desk@pat) = %q", got)
	}
}

// An answer the person's own agent gave counts as theirs and stays listed
// for a week, naming the agent; the person's own answer, an older one and
// one by an agent that does not speak for them are not listed so; a close by
// the person's own agent shows among the closes.
func TestAnAnswerThePersonsAgentGaveStaysListedForAWeek(t *testing.T) {
	now := day0 + 30*86400
	answered := func(n int, by string, at int64) kernel.Question {
		return kernel.Question{N: n, At: day0, By: "a@justin", To: "justin", Text: fmt.Sprintf("q%d?", n),
			Answer: &kernel.Entry{By: by, At: at, Text: fmt.Sprintf("a%d", n)}}
	}
	mine := func(agent string, at int64) bool { return agent == "justin" || agent == "desk@justin" }
	closedByDesk := openTask("shut", now-86400, 0, "", kernel.Question{N: 1, At: day0, By: "a@justin", To: "justin", Text: "drop it?"})
	closedByDesk.Closed = &kernel.Entry{By: "desk@justin", At: now - 86400, Text: "dropped"}
	st := openState(
		openTask("t1", now, 0, "", answered(1, "desk@justin", now-86400), answered(2, "justin", now-86400),
			answered(3, "desk@justin", now-8*86400), answered(4, "w@justin", now-86400)),
		closedByDesk,
	)
	got := Open(st, "p", "justin", 3, mine, now, OpenMax).Text
	if !strings.Contains(got, ", 1 closed by others, 1 answered for you\n") ||
		!strings.Contains(got, "Q1 on t1 · answered for you by desk@justin 2026-12-17: a1 · asked: q1?") ||
		!strings.Contains(got, "Q1 on shut · closed by desk@justin") {
		t.Fatalf("%s", got)
	}
	for _, not := range []string{"Q2 on t1 ·", "Q3 on t1 ·", "a4 · asked"} {
		if strings.Contains(got, not) {
			t.Errorf("listed %q:\n%s", not, got)
		}
	}
}

// Text anyone but the person erased from a task under the objective, open or
// finished, stays listed for a week naming who and when, oldest first; the
// person's own erasures, older ones and those under another objective do
// not.
func TestTextSomeoneElseErasedStaysListedForAWeek(t *testing.T) {
	now := day0 + 30*86400
	open := openTask("t1", now, 0, "")
	open.Redactions = []kernel.Redaction{
		{Event: "bbbbbbbbbbbbbbbbbbbb", By: "desk@justin", At: now - 3600},
		{Event: "cccccccccccccccccccc", By: "justin", At: now - 3600},
		{Event: "dddddddddddddddddddd", By: "desk@justin", At: now - 8*86400},
	}
	shut := openTask("shut", now-86400, 0, "")
	shut.Closed = &kernel.Entry{By: "justin", At: now - 86400, Text: "done with it"}
	shut.Redactions = []kernel.Redaction{{Event: "aaaaaaaaaaaaaaaaaaaa", By: "desk@justin", At: now - 7200}}
	other := openTask("other", now, 0, "")
	other.Objective = "q"
	other.Redactions = []kernel.Redaction{{Event: "eeeeeeeeeeeeeeeeeeee", By: "desk@justin", At: now - 3600}}
	mine := func(agent string, at int64) bool { return agent == "justin" || agent == "desk@justin" }
	got := Open(openState(open, shut, other), "p", "justin", 3, mine, now, OpenMax).Text
	a := strings.Index(got, "shut · text erased by desk@justin 2026-12-18 from event aaaaaaaaaaaa\n")
	b := strings.Index(got, "t1 · text erased by desk@justin 2026-12-18 from event bbbbbbbbbbbb\n")
	if !strings.Contains(got, ", 2 erased by others\n") || a < 0 || b < a {
		t.Fatalf("%s", got)
	}
	for _, not := range []string{"cccc", "dddd", "eeee"} {
		if strings.Contains(got, not) {
			t.Errorf("listed %q:\n%s", not, got)
		}
	}
}
