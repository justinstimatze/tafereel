package view

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A round pushes what is new for the person once, clears a push once its
// question is answered, keeps an old open question current, and saves its
// cursor only when every call succeeded.
func TestNotifyPushesOnceClearsOnAnswerAndResendsAFailedRound(t *testing.T) {
	s, err := OpenStore(t.TempDir(), "justin")
	if err != nil {
		t.Fatal(err)
	}
	q := kernel.Question{ID: "q1", N: 1, At: 1000, By: "a@justin", To: "justin", Text: "ship it?"}
	task := &kernel.Task{ID: "t1", Questions: []kernel.Question{q},
		Sections: map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: "t one"}}}}
	st := &kernel.State{Tasks: map[string]*kernel.Task{"t1": task}}
	var sent, cleared []string
	send := func(it InboxItem) error { sent = append(sent, it.ID); return nil }
	clear := func(id string) error { cleared = append(cleared, id); return nil }
	fail := func(InboxItem) error { return errors.New("host down") }

	if _, _, err := s.Notify(st, "justin", "justin", 2000, fail, clear); err == nil {
		t.Fatal("a failed send returned no error")
	}
	if _, _, err := s.Notify(st, "justin", "justin", 2000, send, clear); err != nil || len(sent) != 1 || sent[0] != "question:q1" {
		t.Fatalf("after a failed round: sent %v, %v", sent, err)
	}
	// Days later the question is still open, far past the inbox's
	// lookback: nothing new, nothing cleared.
	for _, now := range []int64{90000, 180000} {
		if _, _, err := s.Notify(st, "justin", "justin", now, send, clear); err != nil || len(sent) != 1 || len(cleared) != 0 {
			t.Fatalf("an open question at %d: sent %v cleared %v, %v", now, sent, cleared, err)
		}
	}
	task.Questions[0].Answer = &kernel.Entry{By: "justin", At: 180001, Text: "yes"}
	if _, _, err := s.Notify(st, "justin", "justin", 180002, send, clear); err != nil || len(cleared) != 1 || cleared[0] != "question:q1" {
		t.Fatalf("after the answer: cleared %v, %v", cleared, err)
	}
	if _, _, err := s.Notify(st, "justin", "justin", 180003, send, clear); err != nil || len(sent) != 1 || len(cleared) != 1 {
		t.Fatalf("a quiet round sent %v cleared %v", sent, cleared)
	}
}

// A round pushes every current item, however many wait: the pulse's cap
// keeps an agent's context small, and a push costs none. A mention held
// back by a cap would be looked for again only within the lookback, and
// one cron round later than that it would never be pushed. The pulse still
// shows at most InboxMax.
func TestNotifyPushesEveryWaitingItemInOneRoundWhileThePulseStaysCapped(t *testing.T) {
	s, err := OpenStore(t.TempDir(), "justin")
	if err != nil {
		t.Fatal(err)
	}
	task := &kernel.Task{ID: "t1", Sections: map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: "t one"}}}}
	n := InboxMax + 5
	for i := range n {
		task.Comments = append(task.Comments, kernel.Comment{ID: fmt.Sprintf("c%02d", i), By: "a@justin", At: int64(1000 + i), Text: "look", Mentions: []string{"justin"}})
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{"t1": task}}
	var sent []string
	send := func(it InboxItem) error { sent = append(sent, it.ID); return nil }
	if _, _, err := s.Notify(st, "justin", "justin", 2000, send, func(string) error { return nil }); err != nil || len(sent) != n {
		t.Fatalf("one round pushed %d of %d: %v", len(sent), n, err)
	}
	if items, more, _ := Inbox(st, "justin", "justin", 2000, nil); len(items) != InboxMax || more != n-InboxMax {
		t.Fatalf("the pulse shows %d and holds %d back, want %d and %d", len(items), more, InboxMax, n-InboxMax)
	}
}

// A reader with many tasks newly assigned gets them as one line and every
// mention on its own, news never buried under assignments; the next pulse
// shows neither again, and notify pushes the batch as one item, not one per
// task. A few new assignments are still listed one by one.
func TestManyNewAssignmentsAreOneLineAndTheNewsStillShows(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{}}
	for i := range 40 {
		id := fmt.Sprintf("a%02d", i)
		st.Tasks[id] = &kernel.Task{ID: id, Fields: map[string]string{"assignee": "justin"}}
	}
	st.Tasks["m1"] = &kernel.Task{ID: "m1", Comments: []kernel.Comment{{ID: "c1", By: "s@justin", At: 1500, Text: "look here", Mentions: []string{"justin"}}}}
	items, more, keep := Inbox(st, "justin", "justin", 2000, nil)
	if len(items) != 2 || more != 0 || !strings.Contains(items[0].Line, "look here") || !strings.Contains(items[1].Line, "40 tasks newly assigned") {
		t.Fatalf("first pulse: %+v, %d more", items, more)
	}
	seen := map[string]bool{}
	for _, id := range keep {
		seen[id] = true
	}
	if again, more, _ := Inbox(st, "justin", "justin", 2001, seen); len(again) != 0 || more != 0 {
		t.Fatalf("second pulse shows %+v, %d more", again, more)
	}
	for _, id := range []string{"x1", "x2"} {
		st.Tasks[id] = &kernel.Task{ID: id, Fields: map[string]string{"assignee": "justin"}}
	}
	if few, _, _ := Inbox(st, "justin", "justin", 2002, seen); len(few) != 2 || !strings.Contains(few[0].Line, "you are its assignee") {
		t.Fatalf("a few new assignments: %+v", few)
	}

	s, err := OpenStore(t.TempDir(), "justin")
	if err != nil {
		t.Fatal(err)
	}
	var sent []string
	if _, _, err := s.Notify(st, "justin", "justin", 2000, func(it InboxItem) error { sent = append(sent, it.ID); return nil }, func(string) error { return nil }); err != nil || len(sent) != 2 {
		t.Fatalf("notify pushed %d items: %v %v", len(sent), sent, err)
	}
	var cleared []string
	if _, _, err := s.Notify(st, "justin", "justin", 2001, func(it InboxItem) error { sent = append(sent, it.ID); return nil }, func(id string) error { cleared = append(cleared, id); return nil }); err != nil || len(sent) != 2 || len(cleared) != 0 {
		t.Fatalf("a quiet round sent %v and cleared %v: %v", sent, cleared, err)
	}
}

// A mention the pulse's cap held back keeps its place: the cursor stays
// within the lookback of the oldest held back, so a reader who pulses
// again hours later still sees it.
func TestAMentionHeldBackByTheCapPastTheLookbackStillShowsLater(t *testing.T) {
	s, err := OpenStore(t.TempDir(), "justin")
	if err != nil {
		t.Fatal(err)
	}
	task := &kernel.Task{ID: "t1", Sections: map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: "t one"}}}}
	for i := range InboxMax + 2 {
		task.Comments = append(task.Comments, kernel.Comment{ID: fmt.Sprintf("c%02d", i), By: "a@justin", At: int64(1000 + i), Text: fmt.Sprintf("note %02d", i), Mentions: []string{"justin"}})
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{"t1": task}}
	first, err := s.InboxFor(st, "justin", "justin", 10000)
	if err != nil || strings.Contains(first, "note 00") || !strings.Contains(first, "omitted: 2 more") {
		t.Fatalf("first pulse: %q, %v", first, err)
	}
	later, err := s.InboxFor(st, "justin", "justin", 10000+5*InboxLookback)
	if err != nil || !strings.Contains(later, "note 00") || !strings.Contains(later, "note 01") || strings.Contains(later, "note 05") {
		t.Fatalf("a pulse hours later: %q, %v", later, err)
	}
}

// A batch line of new assignments the cap held back shows on the next
// pulse; its assignments are not marked shown until it is.
func TestAssignmentsInAHeldBackBatchLineShowOnALaterPulse(t *testing.T) {
	s, err := OpenStore(t.TempDir(), "justin")
	if err != nil {
		t.Fatal(err)
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{}}
	m := &kernel.Task{ID: "m1"}
	for i := range InboxMax {
		m.Comments = append(m.Comments, kernel.Comment{ID: fmt.Sprintf("c%02d", i), By: "a@justin", At: int64(1000 + i), Text: "look", Mentions: []string{"justin"}})
	}
	st.Tasks["m1"] = m
	for i := range AssignedEach + 2 {
		id := fmt.Sprintf("a%02d", i)
		st.Tasks[id] = &kernel.Task{ID: id, Fields: map[string]string{"assignee": "justin"}}
	}
	first, err := s.InboxFor(st, "justin", "justin", 1100)
	if err != nil || strings.Contains(first, "newly assigned") || !strings.Contains(first, "omitted: 1 more") {
		t.Fatalf("first pulse: %q, %v", first, err)
	}
	next, err := s.InboxFor(st, "justin", "justin", 1200)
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
