package view

import (
	"fmt"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A search finds a task by a word in its title, in a section other than the
// spec, or only in a comment; it ranks a task holding more of the words
// first even when it is older, and leaves out a task holding none.
func TestSearchFindsATaskByAWordInAnySectionOrComment(t *testing.T) {
	evs := []kernel.Recorded{
		ev("file", "plan", 100, kernel.Event{Task: "t1", Sections: map[string]string{"spec": "Speed up the Parser", "done-when": "- [ ] p99 under 50ms"}}),
		ev("file", "plan", 101, kernel.Event{Task: "t2", Sections: map[string]string{"spec": "Tidy the docs", "risks": "the tokenizer may drop quotes"}}),
		ev("file", "plan", 90, kernel.Event{Task: "t3", Sections: map[string]string{"spec": "Rename the flag"}}),
		ev("comment", "w1", 91, kernel.Event{Task: "t3", Text: "the old flag still reaches the tokenizer and the parser"}),
		ev("file", "plan", 104, kernel.Event{Task: "t4", Sections: map[string]string{"spec": "Unrelated work"}}),
	}
	got := Search(kernel.Fold(evs), "TOKENIZER parser", SearchMax).Text
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], "3 tasks match") {
		t.Fatalf("search:\n%s", got)
	}
	for i, want := range []string{
		"t3 open · 2 of 2 words · Rename the flag · in comment by w1: the old flag still reaches the tokenizer and the parser",
		"t2 open · 1 of 2 words · Tidy the docs · in risks: the tokenizer may drop quotes",
		"t1 open · 1 of 2 words · Speed up the Parser · in title: Speed up the Parser",
	} {
		if lines[i+1] != want {
			t.Errorf("line %d: %q, want %q", i+1, lines[i+1], want)
		}
	}
	if strings.Contains(got, "t4") {
		t.Errorf("a task holding no word is shown:\n%s", got)
	}
}

// A search matching more tasks than fit stays under its cap and says how many
// matches it did not show.
func TestSearchStaysUnderTheCapAndNamesWhatItOmits(t *testing.T) {
	var evs []kernel.Recorded
	for i := range 200 {
		evs = append(evs, ev("file", "plan", int64(100+i), kernel.Event{Task: fmt.Sprintf("t%03d", i),
			Sections: map[string]string{"spec": fmt.Sprintf("Cache the latency report, part %d of a long run of the same words", i)}}))
	}
	r := Search(kernel.Fold(evs), "cache latency", SearchMax)
	if len(r.Text) > SearchMax {
		t.Fatalf("%d bytes over a cap of %d", len(r.Text), SearchMax)
	}
	if len(r.Omitted) != 1 || !strings.HasPrefix(r.Omitted[0], "matches: ") || !strings.HasSuffix(r.Omitted[0], " of 200 not shown") {
		t.Fatalf("omitted %v", r.Omitted)
	}
	if !strings.Contains(r.Text, "t199 open") {
		t.Fatalf("the newest match is not shown first:\n%s", r.Text)
	}
}
