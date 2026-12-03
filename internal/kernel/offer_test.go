package kernel

import "testing"

// A reopened task with no evidence since the reopen is work, not a check:
// verify refuses it until someone records the fix, so it is never offered
// to a verifier. Evidence after the reopen makes it a check again.
func TestAReopenedTaskIsNotOfferedToVerifiersUntilEvidenceOfTheFix(t *testing.T) {
	ticked := map[string]*Section{"done-when": {Current: Version{Text: "- [x] it works · fact:seen"}}}
	task := &Task{ID: "t1", Sections: ticked, NotDone: "reopened by a1: it does not work",
		Reopens:  []Reopen{{Entry: Entry{ID: "r1", By: "a1", At: 100}}},
		Evidence: []Entry{{ID: "e0", By: "w1", At: 50}}}
	if offerable(task, "v2", 0, nil) {
		t.Fatal("a reopen with only older evidence was offered to a verifier")
	}
	task.Evidence = append(task.Evidence, Entry{ID: "e1", By: "w1", At: 101})
	if !offerable(task, "v2", 0, nil) {
		t.Fatal("evidence after the reopen does not make it a check again")
	}
}

// A task verify would refuse is work for someone else first, never a check
// to offer: one delegated to the verifier, one whose ticks are older than
// its last change, one with a check called defective and unanswered, and
// one whose done-when is contested.
func TestATaskVerifyWouldRefuseIsNotOfferedToVerifiers(t *testing.T) {
	base := func() *Task {
		return &Task{ID: "t1", NotDone: "w1@justin held this task and cannot verify it",
			Sections: map[string]*Section{"done-when": {Current: Version{Text: "- [x] it works · fact:seen"}}}}
	}
	if !offerable(base(), "v2", 0, nil) {
		t.Fatal("the plain case is not offered")
	}
	d := base()
	d.Fields = map[string]string{"delegate": "v2"}
	if offerable(d, "v2", 0, nil) {
		t.Fatal("offered to its own delegate")
	}
	q := base()
	q.Questions = []Question{{ID: "q1", N: 1, By: "v3", To: "p1", Text: "cannot be shown", Check: "it works"}}
	if offerable(q, "v2", 0, nil) {
		t.Fatal("offered with a check called defective and unanswered")
	}
	st := base()
	st.Evidence = []Entry{{ID: "e1", By: "w1", At: 10, Ref: "commit:abc"}}
	st.Sections["spec"] = &Section{Current: Version{Text: "changed", At: 20}}
	if offerable(st, "v2", 0, nil) {
		t.Fatal("offered with its ticks older than the last change to its spec")
	}
	u := base()
	u.Status = "Verify"
	u.Sections["done-when"] = &Section{Current: Version{Text: "- [ ] it works"}}
	if offerable(u, "v2", 0, nil) {
		t.Fatal("offered in a checking status with a line still open")
	}
	c := base()
	c.Contested = []Contest{{Section: "done-when"}}
	if offerable(c, "v2", 0, nil) {
		t.Fatal("offered with its done-when contested")
	}
}
