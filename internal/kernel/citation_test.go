package kernel

import (
	"strings"
	"testing"
)

// A done-when line's citation is any " · " segment after its claim typed
// <kind>:<value> with a known kind, so "claim · how it was checked ·
// commit:abc" cites commit abc and prose may follow the value. The claim
// itself never counts, nor does an unknown kind or an empty value.
func TestACitationMayBeAnySegmentAfterTheClaim(t *testing.T) {
	cases := []struct {
		line, kind, val string
	}{
		{"- [x] it works · commit:abc123", "commit", "abc123"},
		{"- [x] it works · PR run · commit:a852fb5", "commit", "a852fb5"},
		{"- [x] it works · commit:600a03da9 (3 passed; 0 failed)", "commit", "600a03da9"},
		{"- [x] it works · walked by hand · pr:42 merged", "pr", "42"},
		{"- [x] commit:abc is the claim, not a citation", "", ""},
		{"- [x] it works · note:abc", "", ""},
		{"- [x] it works · commit:", "", ""},
		{"- [x] it works · seen it", "", ""},
	}
	for _, c := range cases {
		kind, val, ok := Citation(c.line)
		if kind != c.kind || val != c.val || ok != (c.kind != "") {
			t.Errorf("%q cites %q:%q (%v), want %q:%q", c.line, kind, val, ok, c.kind, c.val)
		}
	}
	if p := DoneWhenProblems("- [x] it works · PR run · commit:a852fb5\n- [x] also · seen it"); len(p) != 1 || !strings.HasPrefix(p[0], "line 2 ticked without a typed citation after ' · ': - [x] also · seen it; ") {
		t.Fatalf("problems: %q", p)
	}
}
