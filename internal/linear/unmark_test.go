package linear

import "testing"

// Text that differs only by what Linear's editor does to markdown it
// stores is the same text; a real edit, or a real link whose text is not
// its own address, is not.
func TestLinearsMarkdownRewritesAreNoEdit(t *testing.T) {
	cases := []struct {
		was, now string
		same     bool
	}{
		{"- [x] run deploy.sh", "- [X] run [deploy.sh](<http://deploy.sh>)", true},
		{"set RATE*_BASE in tests", "set RATE\\*\\_BASE in **tests**", true},
		{"- [x] ci passes · run:https://example.com/runs/4", "- [X] ci passes · run:[https://example.com/runs/4](<https://example.com/runs/4>)", true},
		{"see https://example.com/a", "see [https://example.com/b](<https://example.com/b>)", false},
		{"see docs", "see [docs](https://example.com/docs)", false},
		{"- [x] db/__tests__/cap.spec.ts passes", "- [X] db/**tests**/cap.spec.ts passes", true},
		{"run deploy.sh", "run build.sh", false},
	}
	for _, c := range cases {
		if got := same("done-when", c.was, c.now); got != c.same {
			t.Errorf("same(%q, %q) = %v", c.was, c.now, got)
		}
	}
}
