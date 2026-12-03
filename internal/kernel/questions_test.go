package kernel

import (
	"strings"
	"testing"
)

func askEv(id string, at int64, text, to string) Recorded {
	return Recorded{Event: Event{V: 1, Kind: KindAsk, Task: "t1", Text: text, To: to}, ID: id, Agent: "w", At: at}
}

func answerEv(id string, at int64, ref, text string) Recorded {
	return Recorded{Event: Event{V: 1, Kind: KindAnswer, Task: "t1", Answers: ref, Text: text}, ID: id, Agent: "p", At: at}
}

// Asks are numbered in fold order; an answer closes one named by number or
// by the ask's id, once. An answer to a question the task lacks, or a
// second answer, is dropped with the reason.
func TestAnAnswerClosesTheQuestionItNamesOnce(t *testing.T) {
	ask2 := strings.Repeat("b", 40)
	st := Fold([]Recorded{filed(),
		askEv("a", 2, "Which region?", "justin"), askEv(ask2, 3, "Keep the flag?", ""),
		answerEv("c", 4, "Q1", "us-east"), answerEv("d", 5, ask2, "no"),
		answerEv("e", 6, "Q1", "eu-west"), answerEv("g", 7, "Q9", "?"),
	})
	qs := st.Tasks["t1"].Questions
	if len(qs) != 2 || qs[0].N != 1 || qs[1].N != 2 || qs[0].To != "justin" {
		t.Fatalf("questions %+v", qs)
	}
	if qs[0].Answer == nil || qs[0].Answer.Text != "us-east" || qs[1].Answer == nil || qs[1].Answer.Text != "no" {
		t.Fatalf("answers %+v %+v", qs[0].Answer, qs[1].Answer)
	}
	if len(st.Tasks["t1"].OpenQuestions()) != 0 {
		t.Fatal("an answered question is still open")
	}
	var why []string
	for _, o := range st.Orphans {
		why = append(why, o.Reason)
	}
	all := strings.Join(why, " | ")
	if !strings.Contains(all, "Q1 on t1 is already answered") || !strings.Contains(all, "no question on t1: Q9") {
		t.Fatalf("orphans: %s", all)
	}
	open := Fold([]Recorded{filed(), askEv("a", 2, "Which region?", ""), askEv("b", 3, "Why?", ""), answerEv("c", 4, "Q2", "because")}).Tasks["t1"].OpenQuestions()
	if len(open) != 1 || open[0].N != 1 {
		t.Fatalf("open questions %+v", open)
	}
}

func TestAnAskOrAnswerOutOfShapeIsRefused(t *testing.T) {
	bad := map[string]Event{
		"ask without text":      {Kind: KindAsk},
		"answer without text":   {Kind: KindAnswer, Answers: "Q1"},
		"answer naming nothing": {Kind: KindAnswer, Text: "x"},
		"answer naming Q0":      {Kind: KindAnswer, Text: "x", Answers: "Q0"},
		"answer naming junk":    {Kind: KindAnswer, Text: "x", Answers: "the first one"},
		"to on an answer":       {Kind: KindAnswer, Text: "x", Answers: "Q1", To: "justin"},
		"to with a space":       {Kind: KindAsk, Text: "x", To: "two people"},
		"answers on an ask":     {Kind: KindAsk, Text: "x", Answers: "Q1"},
	}
	for name, e := range bad {
		e.V, e.Task = 1, "t1"
		if err := e.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Q0 and a number past the last question name nothing, rather than
// reaching outside the list.
func TestAQuestionNumberOutsideTheListNamesNothing(t *testing.T) {
	task := &Task{ID: "t1", Questions: []Question{{N: 1, ID: "a"}}}
	for _, ref := range []string{"Q0", "Q2", "Q-1"} {
		if task.question(ref) != nil || CheckAnswer(task, ref) == nil {
			t.Errorf("%s named a question", ref)
		}
	}
}

// An answer naming its ask by id folds after the ask even when both carry
// the same second and the answer's id sorts first; the tie is forced both
// ways and the answer counts each time.
func TestAnAnswerWrittenInTheSameSecondAsItsAskCountsWhicheverOidSortsFirst(t *testing.T) {
	lo, hi := strings.Repeat("1", 40), strings.Repeat("e", 40)
	for _, ids := range [][2]string{{lo, hi}, {hi, lo}} {
		ask, ans := ids[0], ids[1]
		st := Fold([]Recorded{filed(), askEv(ask, 5, "Which region?", ""), answerEv(ans, 5, ask, "us-east")})
		qs := st.Tasks["t1"].Questions
		if len(qs) != 1 || qs[0].Answer == nil || qs[0].Answer.Text != "us-east" {
			t.Fatalf("ask %s… answer %s…: questions %+v", ask[:4], ans[:4], qs)
		}
	}
}
