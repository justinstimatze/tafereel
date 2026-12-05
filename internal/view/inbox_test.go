package view

import (
	"fmt"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A reader with many tasks newly assigned gets them as one line and every
// mention on its own, news never buried under assignments; the next pulse
// shows neither again. A few new assignments are still listed one by one.
func TestManyNewAssignmentsAreOneLineAndTheNewsStillShows(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{}}
	for i := range 40 {
		id := fmt.Sprintf("a%02d", i)
		st.Tasks[id] = &kernel.Task{ID: id, Fields: map[string]string{"assignee": "casey"}}
	}
	st.Tasks["m1"] = &kernel.Task{ID: "m1", Comments: []kernel.Comment{{ID: "c1", By: "s@casey", At: 1500, Text: "look here", Mentions: []string{"casey"}}}}
	items, more, keep := Inbox(st, "casey", "casey", 2000, nil)
	if len(items) != 2 || more != 0 || !strings.Contains(items[0].Line, "look here") || !strings.Contains(items[1].Line, "40 tasks newly assigned") {
		t.Fatalf("first pulse: %+v, %d more", items, more)
	}
	seen := map[string]bool{}
	for _, id := range keep {
		seen[id] = true
	}
	if again, more, _ := Inbox(st, "casey", "casey", 2001, seen); len(again) != 0 || more != 0 {
		t.Fatalf("second pulse shows %+v, %d more", again, more)
	}
	for _, id := range []string{"x1", "x2"} {
		st.Tasks[id] = &kernel.Task{ID: id, Fields: map[string]string{"assignee": "casey"}}
	}
	if few, _, _ := Inbox(st, "casey", "casey", 2002, seen); len(few) != 2 || !strings.Contains(few[0].Line, "you are its assignee") {
		t.Fatalf("a few new assignments: %+v", few)
	}
}

// A mention the pulse's cap held back keeps its place: the cursor stays
// within the lookback of the oldest held back, so a reader who pulses
// again hours later still sees it.
func TestAMentionHeldBackByTheCapPastTheLookbackStillShowsLater(t *testing.T) {
	s, err := OpenStore(t.TempDir(), "casey")
	if err != nil {
		t.Fatal(err)
	}
	task := &kernel.Task{ID: "t1", Sections: map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: "t one"}}}}
	for i := range InboxMax + 2 {
		task.Comments = append(task.Comments, kernel.Comment{ID: fmt.Sprintf("c%02d", i), By: "a@casey", At: int64(1000 + i), Text: fmt.Sprintf("note %02d", i), Mentions: []string{"casey"}})
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{"t1": task}}
	first, err := s.InboxFor(st, "casey", "casey", 10000)
	if err != nil || strings.Contains(first, "note 00") || !strings.Contains(first, "omitted: 2 more") {
		t.Fatalf("first pulse: %q, %v", first, err)
	}
	later, err := s.InboxFor(st, "casey", "casey", 10000+5*InboxLookback)
	if err != nil || !strings.Contains(later, "note 00") || !strings.Contains(later, "note 01") || strings.Contains(later, "note 05") {
		t.Fatalf("a pulse hours later: %q, %v", later, err)
	}
}

// A batch line of new assignments the cap held back shows on the next
// pulse; its assignments are not marked shown until it is.
func TestAssignmentsInAHeldBackBatchLineShowOnALaterPulse(t *testing.T) {
	s, err := OpenStore(t.TempDir(), "casey")
	if err != nil {
		t.Fatal(err)
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{}}
	m := &kernel.Task{ID: "m1"}
	for i := range InboxMax {
		m.Comments = append(m.Comments, kernel.Comment{ID: fmt.Sprintf("c%02d", i), By: "a@casey", At: int64(1000 + i), Text: "look", Mentions: []string{"casey"}})
	}
	st.Tasks["m1"] = m
	for i := range AssignedEach + 2 {
		id := fmt.Sprintf("a%02d", i)
		st.Tasks[id] = &kernel.Task{ID: id, Fields: map[string]string{"assignee": "casey"}}
	}
	first, err := s.InboxFor(st, "casey", "casey", 1100)
	if err != nil || strings.Contains(first, "newly assigned") || !strings.Contains(first, "omitted: 1 more") {
		t.Fatalf("first pulse: %q, %v", first, err)
	}
	next, err := s.InboxFor(st, "casey", "casey", 1200)
	if err != nil || !strings.Contains(next, fmt.Sprintf("%d tasks newly assigned", AssignedEach+2)) {
		t.Fatalf("the next pulse: %q, %v", next, err)
	}
}

// An agent that asked a question is shown the answer once, on its next
// pulse after it lands. The person who answered is not shown their own
// answer, and nobody is shown the answer to someone else's question.
func TestTheAskerIsShownTheAnswerToItsQuestionOnce(t *testing.T) {
	answered := func(n int, id, by string) kernel.Question {
		return kernel.Question{ID: "q" + id, N: n, At: 1000, By: by, To: "casey", Text: "ship it?",
			Answer: &kernel.Entry{ID: "a" + id, By: "connector@casey", At: 1500, Text: "supermoon"}}
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{"t1": {ID: "t1",
		Questions: []kernel.Question{answered(1, "1", "dev@casey"), answered(2, "2", "dev@avery")},
		Sections:  map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: "t one"}}}}}}
	items, _, keep := Inbox(st, "dev@casey", "", 2000, nil)
	if len(items) != 1 || items[0].ID != "answer:a1" || !strings.Contains(items[0].Line, "Q1 on t one answered by connector@casey: supermoon") {
		t.Fatalf("the asker's inbox: %+v", items)
	}
	seen := map[string]bool{}
	for _, id := range keep {
		seen[id] = true
	}
	if again, _, _ := Inbox(st, "dev@casey", "", 2001, seen); len(again) != 0 {
		t.Fatalf("the answer was shown twice: %+v", again)
	}
	// connector@casey answers for the person whose agent asked.
	if mine, _, _ := Inbox(st, "connector@casey", "dev@casey", 2000, nil); len(mine) != 0 {
		t.Fatalf("the answerer was shown its own answer: %+v", mine)
	}
}
