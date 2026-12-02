package gate

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A filing may name its objective by id or by words of its title, in any
// case and spacing; words that match no title, or two, are refused naming
// the candidates, and nothing is filed.
func TestAFilingNamesItsObjectiveByIdOrTitleWords(t *testing.T) {
	g, s := batchFixture(t)
	for id, title := range map[string]string{"agents-do-better": "Agents do better on tafereel than on Linear", "hardening": "Hardening on the git store", "open-it": "Open it"} {
		if _, err := g.Repo.WriteObjective(s, id, kernel.Objective{V: 1, Title: title}, g.Auth, 50); err != nil {
			t.Fatal(err)
		}
	}
	for task, ref := range map[string]string{"a": "agents-do-better", "b": "hardening  ON the", "c": "open it", "d": "git"} {
		if _, err := g.Append(s, file(task, ref)); err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
	}
	st, _ := g.Read()
	for task, want := range map[string]string{"a": "agents-do-better", "b": "hardening", "c": "open-it", "d": "hardening"} {
		if got := st.Tasks[task].Objective; got != want {
			t.Errorf("task %s filed under %q, want %q", task, got, want)
		}
	}
	for ref, want := range map[string]string{"gi": "objective gi has not been written", "nonesuch": "objective nonesuch has not been written", "on": "agents-do-better, hardening"} {
		_, err := g.Append(s, file("x-"+ref, ref))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want a refusal naming %q, got %v", ref, want, err)
		}
	}
}
