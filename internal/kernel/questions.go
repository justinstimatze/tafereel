package kernel

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// An ask puts an open question on a task; an answer closes one, named by
// its number (Q3) or its event id. Questions are numbered in the fold's
// order, so every reader numbers them alike.
const (
	KindAsk    = "ask"
	KindAnswer = "answer"
)

// Question is an ask and, once given, its answer.
type Question struct {
	N    int    `json:"n"` // Q<n>
	ID   string `json:"id"`
	By   string `json:"by"`
	At   int64  `json:"at"`
	Text string `json:"text"`
	To   string `json:"to,omitempty"` // who should answer
	// Check is the claim of the done-when line the ask calls a defective
	// check, as it read when asked; verify waits while such a question is open.
	Check  string `json:"check,omitempty"`
	Answer *Entry `json:"answer,omitempty"`
}

var (
	questionRe = regexp.MustCompile(`^Q[1-9][0-9]{0,4}$`)
	oidRe      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	toRe       = regexp.MustCompile(`^[^\s,]{1,64}$`)
)

func validateQuestion(e Event) error {
	if strings.TrimSpace(e.Text) == "" {
		return fmt.Errorf("event: %s needs text", e.Kind)
	}
	if e.Kind == KindAnswer && !questionRe.MatchString(e.Answers) && !oidRe.MatchString(e.Answers) {
		return fmt.Errorf("event: answer names the question it closes, Q3 or the ask's id, not %q", e.Answers)
	}
	if e.Check < 0 || e.Check > 0 && e.Kind != KindAsk {
		return fmt.Errorf("event: check %d: only an ask names a done-when line, by its number from 1", e.Check)
	}
	if e.To != "" && (e.Kind != KindAsk || !toRe.MatchString(e.To)) {
		return fmt.Errorf("event: to %q: an ask may name one agent or person to answer it", e.To)
	}
	return nil
}

// applyQuestion folds an ask or an answer into t, or says why it cannot.
func applyQuestion(t *Task, e Recorded) string {
	if e.Kind == KindAsk {
		claim, err := CheckDefect(t, e.Check)
		if err != nil {
			return err.Error()
		}
		t.Questions = append(t.Questions, Question{N: len(t.Questions) + 1, ID: e.ID, By: e.Agent, At: e.At, Text: e.Text, To: e.To, Check: claim})
		return ""
	}
	if err := CheckAnswer(t, e.Answers); err != nil {
		return err.Error()
	}
	t.question(e.Answers).Answer = &Entry{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text}
	return ""
}

// CheckDefect gives the claim done-when line n of t makes, for an ask that
// calls it a defective check, or refuses a line that is no checklist item.
// n of 0 is an ordinary question. The gate runs it before writing; the fold again.
func CheckDefect(t *Task, n int) (string, error) {
	if n == 0 {
		return "", nil
	}
	var lines []string
	if dw := t.Sections["done-when"]; dw != nil {
		lines = strings.Split(dw.Current.Text, "\n")
	}
	if n <= len(lines) {
		if c := Claims(lines[n-1]); c != "" {
			return c, nil
		}
	}
	return "", fmt.Errorf("check names done-when line %d of %s, which is not a checklist item; give the number of the line you call defective", n, t.ID)
}

// DefectiveChecks are t's open questions calling a done-when line defective.
func (t *Task) DefectiveChecks() []Question {
	var out []Question
	for _, q := range t.OpenQuestions() {
		if q.Check != "" {
			out = append(out, q)
		}
	}
	return out
}

// CheckAnswer refuses an answer to a question t does not have, or one
// already answered. The gate runs it before writing; the fold again.
func CheckAnswer(t *Task, ref string) error {
	q := t.question(ref)
	switch {
	case q == nil:
		return fmt.Errorf("answer names no question on %s: %s", t.ID, ref)
	case q.Answer != nil:
		return fmt.Errorf("Q%d on %s is already answered (%s)", q.N, t.ID, q.Answer.ID)
	}
	return nil
}

// AskID is the event id of the ask ref (Q3 or an id) names on t, or "" when
// t has no such question. The gate writes it in place of Q<n>, so the fold
// orders the answer after its ask and a later ask cannot renumber it.
func AskID(t *Task, ref string) string {
	if q := t.question(ref); q != nil {
		return q.ID
	}
	return ""
}

func (t *Task) question(ref string) *Question {
	if n, err := strconv.Atoi(strings.TrimPrefix(ref, "Q")); err == nil && strings.HasPrefix(ref, "Q") {
		if n >= 1 && n <= len(t.Questions) {
			return &t.Questions[n-1]
		}
		return nil
	}
	for i := range t.Questions {
		if t.Questions[i].ID == ref {
			return &t.Questions[i]
		}
	}
	return nil
}

// OpenQuestions are the asks on t still waiting for an answer.
func (t *Task) OpenQuestions() []Question {
	var out []Question
	for _, q := range t.Questions {
		if q.Answer == nil {
			out = append(out, q)
		}
	}
	return out
}
