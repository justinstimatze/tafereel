package view

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// buried is a task whose good news came last: a red check, a question
// nobody answered and a reopen, each under a pile of green evidence and a
// cheerful handoff. verdictAt dates vera's verdict: before the reopen (200)
// it does not count, after it the task is Done again.
func buried(verdictAt int64) *kernel.State {
	file := ev("file", "alice", 100, kernel.Event{Objective: "o1", Sections: map[string]string{
		"spec": "Ship the login fix.", "done-when": "- [x] suite green · run:77"}})
	evs := []kernel.Recorded{file,
		ev("evidence", "bob", 110, kernel.Event{Ref: "run:41", Text: "RED: TestLogin fails"}),
		ev("ask", "alice", 115, kernel.Event{Text: "may tokens be logged?"}),
	}
	green := func(from int64) {
		for i := int64(0); i < 10; i++ {
			evs = append(evs, ev("evidence", "bob", from+i, kernel.Event{Ref: "run:77", Text: strings.Repeat("all fine here ", 25)}))
		}
	}
	green(120)
	evs = append(evs, ev("reopen", "dana", 200, kernel.Event{Of: "vera", Text: "login still broken on staging"}))
	green(210)
	evs = append(evs, ev("handoff", "bob", 230, kernel.Event{Text: "all done, looks good"}))
	return kernel.FoldWith(evs, kernel.Opts{Done: []kernel.Lease{
		{OID: "v1", Task: "t1", State: "done", Holder: "vera", At: verdictAt, Checked: file.ID}}})
}

func wants(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

// A brief whose cap cut the red check says evidence was cut and names the
// read that shows it, and that read does.
func TestABriefThatCutAFailedCheckNamesTheLogThatShowsIt(t *testing.T) {
	tk := buried(300).Tasks["t1"]
	r := Brief(tk, nil, BriefMax)
	if strings.Contains(r.Text, "RED") {
		t.Fatal("the fixture does not bury the red check")
	}
	wants(t, "brief", r.Text, "evidence: 17 of 21 not shown", "what was cut: tafereel log -task t1 (-order ")
	if len(r.Text) > BriefMax {
		t.Fatalf("brief is %d bytes, cap %d", len(r.Text), BriefMax)
	}
	wants(t, "log -order evidence", Log(tk, nil, "evidence", 0, 0).Text, "RED: TestLogin fails")
}

// A reopen outlives the verdict that follows it: the brief, the export in
// either detail and a person's pulse all still say it happened and why.
func TestAReopenStaysInSightAfterTheTaskIsVerifiedAgain(t *testing.T) {
	st := buried(300)
	tk := st.Tasks["t1"]
	if tk.Done == nil {
		t.Fatal("the fixture is not Done again")
	}
	const why = "login still broken on staging"
	wants(t, "brief", Brief(tk, nil, BriefMax).Text, "reopened before: 1 verdict(s) revoked, last vera's by dana: "+why, "tafereel log -task t1 -order reopens")
	for _, d := range []string{Summary, Full} {
		b, _ := json.Marshal(ExportOf(st, nil, nil, Filter{Detail: d}))
		wants(t, "export "+d, string(b), `"reopened":[{`, why, `"was":"done","of":"vera"`)
	}
	wants(t, "person's pulse", PersonPulse(PersonIn{State: st, Person: "casey", Now: 400, Since: 250}, PersonPulseMax).Text,
		"- shipped: Ship the login fix. (t1) (verified by vera", "reopened before: 1 verdict(s) revoked", why, "; 1 question(s) never answered)")
	// Told once while the done line still carries it.
	if b := Brief(buried(190).Tasks["t1"], nil, BriefMax).Text; strings.Count(b, why) != 1 {
		t.Errorf("the standing reopen is not told exactly once:\n%s", b)
	}
}

// A verdict that does not count is on a person's pulse whether nobody holds
// the task or someone does.
func TestAPersonsPulseShowsAVerdictThatDoesNotCount(t *testing.T) {
	st := buried(190)
	in := PersonIn{State: st, Person: "casey", Now: 400, Since: 250}
	const mark = "Ship the login fix. (t1) [verdict does not count: reopened by dana: login still broken on staging]"
	wants(t, "unheld", PersonPulse(in, PersonPulseMax).Text, "- stuck: "+mark)
	in.Claimed = map[string]bool{"t1": true}
	in.Lease = func(string) *kernel.Lease { return &kernel.Lease{State: "claimed", Holder: "bob", Expires: 900} }
	wants(t, "held", PersonPulse(in, PersonPulseMax).Text, "- in progress: "+mark+": bob")
}

// One policy change can stop many verdicts at once: past AssignedEach they
// are one counted line, so what is in progress stays in sight, and a reopened
// task beside them keeps its own line.
func TestManyDeadVerdictsAreOneLineOnAPersonsPulse(t *testing.T) {
	pulse := func(dead int) string {
		ts := map[string]*kernel.Task{"r1": {ID: "r1", NotDone: "reopened by dana: still broken"}, "p1": {ID: "p1"}}
		for i := range dead {
			id := fmt.Sprintf("d%03d", i)
			ts[id] = &kernel.Task{ID: id, NotDone: "vera does not hold the verifier role under the current policy"}
		}
		return PersonPulse(PersonIn{State: &kernel.State{Tasks: ts}, Person: "casey", Now: 200, Since: 50, Claimed: map[string]bool{"p1": true},
			Lease: func(string) *kernel.Lease { return &kernel.Lease{State: "claimed", Holder: "bob", Expires: 900} }}, PersonPulseMax).Text
	}
	many := pulse(150)
	wants(t, "many", many, "## no objective: 151 stuck, 1 in progress", "- in progress: p1: bob", "- stuck: r1 [verdict does not count: reopened by dana: still broken]",
		"- stuck: 150 tasks whose verdict does not count, one of them d000 [verdict does not count: vera does not hold")
	if strings.Contains(many, "d001") || strings.Contains(many, "omitted:") {
		t.Errorf("the dead verdicts are listed one by one:\n%s", many)
	}
	wants(t, "few", pulse(AssignedEach), "4 stuck", "- stuck: d000 [", "- stuck: d001 [", "- stuck: d002 [")
}

// Whoever verified a task hears once that a re-check reopened it.
func TestTheVerifierHearsThatItsTaskWasReopened(t *testing.T) {
	st := buried(190)
	items, _, keep := Inbox(st, "vera", "", 0, nil)
	if len(items) != 1 || items[0].Line != "dana reopened Ship the login fix., which vera verified: login still broken on staging" {
		t.Fatalf("vera's inbox: %+v", items)
	}
	if again, _, _ := Inbox(st, "vera", "", 200, set(keep)); len(again) != 0 {
		t.Fatalf("told twice: %+v", again)
	}
	// A reader whose last pulse came well after the reopen is not told of it
	// now: a store from before reopens were told holds no id for it.
	if old, _, _ := Inbox(st, "vera", "", 201+InboxLookback, nil); len(old) != 0 {
		t.Fatalf("told of a reopen from before the lookback: %+v", old)
	}
	for _, other := range []string{"bob", "dana"} {
		if items, _, _ := Inbox(st, other, "", 0, nil); len(items) != 0 {
			t.Fatalf("%s is told of vera's miss: %+v", other, items)
		}
	}
}

// Open questions put to someone else, or to no one, are counted on a
// person's pulse without their text; a new one alone is enough to say so,
// an old one alone is not news.
func TestAPersonsPulseCountsOpenQuestionsPutToOthersOrNoOne(t *testing.T) {
	tk := &kernel.Task{ID: "t1", Questions: []kernel.Question{
		{N: 1, By: "bob", At: 100, Text: "secret plan?"}, {N: 2, By: "bob", To: "avery", At: 100, Text: "x"},
		{N: 3, By: "bob", At: 100, Text: "x", Answer: &kernel.Entry{By: "avery"}}}}
	st := openState(tk)
	got := PersonPulse(PersonIn{State: st, Person: "casey", Now: 200, Since: 50}, PersonPulseMax).Text
	wants(t, "pulse", got, "open questions not put to you: 1 to someone else, 1 to no one; tafereel_export lists them under decisions")
	if strings.Contains(got, "secret plan") {
		t.Errorf("shows a question not put to casey:\n%s", got)
	}
	if quiet := PersonPulse(PersonIn{State: st, Person: "casey", Now: 200, Since: 150}, PersonPulseMax).Text; quiet != "" {
		t.Errorf("an old question alone broke a quiet pulse:\n%s", quiet)
	}
	tk.Questions[0].At = 300
	if quiet := PersonPulse(PersonIn{State: st, Person: "casey", Now: 200, Since: 150}, PersonPulseMax).Text; quiet != "" {
		t.Errorf("a question dated after now broke a quiet pulse:\n%s", quiet)
	}
}

// The log is the whole record: questions with their answers, and reopens of
// both kinds, each under its event id and readable as a kind of its own.
func TestTheLogHoldsQuestionsAnswersAndReopens(t *testing.T) {
	tk := buried(300).Tasks["t1"]
	tk.Questions = append(tk.Questions, kernel.Question{N: 2, ID: "q2", By: "bob", To: "alice", At: 116, Text: "which region?",
		Answer: &kernel.Entry{ID: "a2", By: "alice", At: 117, Text: "eu-west"}})
	tk.Uncloses = []kernel.Unclose{{Entry: kernel.Entry{ID: "u1", By: "pat", At: 240, Text: "not a duplicate"},
		Closed: kernel.Entry{ID: "c1", By: "alice", Text: "same as t9"}, ClosedAs: "duplicate"}}
	qs := Log(tk, nil, "questions", 0, 0).Text
	wants(t, "questions", qs, "question Q1 (open) "+tk.Questions[0].ID+" by alice at 115:\nmay tokens be logged?",
		"question Q2 (answered) q2 by bob at 116 to alice:\nwhich region?", "answer to Q2 a2 by alice at 117:\neu-west")
	rs := Log(tk, nil, "reopens", 0, 0).Text
	wants(t, "reopens", rs, "reopened "+tk.Reopens[0].ID+" by dana at 200, revoking vera's verdict:\nlogin still broken on staging",
		"reopened u1 by pat at 240, taking back the close c1 by alice as duplicate (same as t9):\nnot a duplicate")
	if got := reopened(tk); len(got) != 2 || got[1] != (ExportReopen{ID: "u1", By: "pat", At: 240, Text: "not a duplicate", Was: "closed", Of: "alice"}) {
		t.Errorf("the export's reopens, oldest first: %+v", got)
	}
	tk.Uncloses[0].At = 150
	if got := reopened(tk); got[0].ID != "u1" {
		t.Errorf("a close taken back before the reopen is not listed first: %+v", got)
	}
	wants(t, "newest", Log(tk, nil, "", 0, 0).Text, "may tokens be logged?", "eu-west", "revoking vera's verdict", "not a duplicate")
}

// The notes on earlier handoffs and comments are paid for too when the brief
// is cut, so a full brief on a busy task still keeps to its cap.
func TestACutBriefPaysForEveryNoteItCarries(t *testing.T) {
	// Each count of questions leaves the cut at another place, so some of
	// them end with the omitted line at its longest.
	for n := range 10 {
		tk := buried(300).Tasks["t1"]
		for i := range n {
			tk.Questions = append(tk.Questions, kernel.Question{N: i + 2, ID: strings.Repeat("a", 40), By: "bob", Text: strings.Repeat("why? ", 20)})
		}
		for range 10 {
			tk.Handoffs = append(tk.Handoffs, kernel.Entry{ID: "h", By: "bob", Text: strings.Repeat("ok ", 500)})
			tk.Comments = append(tk.Comments, kernel.Comment{ID: "c", By: "bob", Text: "noted"})
		}
		r := Brief(tk, nil, BriefMax)
		wants(t, "brief", r.Text, "earlier handoffs: 10 (", "earlier comments: 7 (", "what was cut: tafereel log -task t1 (")
		if len(r.Text) > BriefMax {
			t.Errorf("with %d more questions the brief is %d bytes, cap %d", n, len(r.Text), BriefMax)
		}
	}
}

// A question too long for the brief is cut by name.
func TestABriefNamesTheQuestionItCut(t *testing.T) {
	tk := &kernel.Task{ID: "t1", Questions: []kernel.Question{{N: 1, ID: "q1", By: "bob", Text: strings.Repeat("why? ", 2000)}}}
	r := Brief(tk, nil, BriefMax)
	wants(t, "omitted", fmt.Sprint(r.Omitted), "question Q1: ", " of 10000 bytes")
	if len(r.Text) > BriefMax {
		t.Fatalf("brief is %d bytes, cap %d", len(r.Text), BriefMax)
	}
}
