package kernel

import (
	"strings"
	"testing"
)

// Verify's refusal of a ticked line with no typed citation says how to
// cite it: the typed form of a loose one, file: as path:, else the kinds.
func TestAnUncitedTickSaysHowToCiteIt(t *testing.T) {
	probs := strings.Join(DoneWhenProblems("- [x] exports · file:scripts/export.sh:227\n- [x] merged · PR #12\n- [x] it works"), "\n")
	for _, want := range []string{"as ' · path:scripts/export.sh:227'", "as ' · pr:12'", "it works; end it with ' · ' and a typed citation: commit:<sha>"} {
		if !strings.Contains(probs, want) {
			t.Fatalf("want %q in:\n%s", want, probs)
		}
	}
}
