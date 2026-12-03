package view

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// An imported task's brief says when the import last wrote to it: the
// newest of its sections, evidence, comments and status moves, counting
// only the import's own writes. A task nobody imported has no such line.
func TestAnImportedTasksBriefShowsWhenTheImportLastWroteToIt(t *testing.T) {
	file := ev("file", "linear", 100, kernel.Event{Sections: map[string]string{
		"spec": "s", "done-when": "- [ ] d", "source": "linear ACME-1 https://example.test/1\nupdated x",
	}})
	at := func(evs ...kernel.Recorded) string {
		r := Brief(kernel.Fold(append([]kernel.Recorded{file}, evs...)).Tasks["t1"], nil, BriefMax)
		for _, line := range strings.Split(r.Text, "\n") {
			if strings.HasPrefix(line, "imported: linear last wrote to it ") {
				return strings.Fields(line)[6]
			}
		}
		t.Fatalf("no imported line:\n%s", r.Text)
		return ""
	}
	if got := at(); got != "1970-01-01T00:01:40Z," {
		t.Errorf("filed only: %s", got)
	}
	agent := []kernel.Recorded{
		ev("patch", "w1", 900, kernel.Event{Section: "notes", Text: "agent note"}),
		ev("evidence", "w1", 901, kernel.Event{Text: "agent ran it"}),
		ev("comment", "w1", 902, kernel.Event{Text: "agent says"}),
		ev("status", "w1", 903, kernel.Event{Status: "In Review"}),
	}
	if got := at(agent...); got != "1970-01-01T00:01:40Z," {
		t.Errorf("an agent's writes moved the import's time: %s", got)
	}
	for _, c := range []struct {
		name string
		e    kernel.Recorded
		want string
	}{
		{"section", ev("patch", "linear", 200, kernel.Event{Section: "spec", Base: file.ID, Text: "s2"}), "1970-01-01T00:03:20Z,"},
		{"evidence", ev("evidence", "linear", 300, kernel.Event{Text: "a Linear comment"}), "1970-01-01T00:05:00Z,"},
		{"comment", ev("comment", "linear", 400, kernel.Event{Text: "c"}), "1970-01-01T00:06:40Z,"},
		{"status", ev("status", "linear", 950, kernel.Event{Status: "Todo"}), "1970-01-01T00:15:50Z,"},
	} {
		if got := at(append(agent, c.e)...); got != c.want {
			t.Errorf("import's %s at %d: got %s, want %s", c.name, c.e.At, got, c.want)
		}
	}
	newer := ev("evidence", "linear", 300, kernel.Event{Text: "a Linear comment"})
	older := ev("comment", "linear", 150, kernel.Event{Text: "an older one"})
	if got := at(newer, older); got != "1970-01-01T00:05:00Z," {
		t.Errorf("an older write read after a newer one won: %s", got)
	}
	plain := Brief(kernel.Fold(fixture()).Tasks["t1"], nil, BriefMax)
	if strings.Contains(plain.Text, "imported:") {
		t.Errorf("a task nobody imported has an imported line:\n%s", plain.Text)
	}
}
