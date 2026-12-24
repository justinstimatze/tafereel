package dedent

import "testing"

func TestDedent(t *testing.T) {
	for in, want := range map[string]string{
		"":                          "",
		"a\n  b\n":                  "a\n  b\n",
		"  a\n    b\n  c":           "a\n  b\nc",
		"    a\n  \n\n    b\n":      "a\n\n\nb\n",
		"\ta\n    b":                "\ta\n    b",
		"\t  a\n\t b\n":             " a\nb\n",
		"      \n  deep\n   deeper": "\ndeep\n deeper",
	} {
		if got := Dedent(in); got != want {
			t.Errorf("Dedent(%q) = %q, want %q", in, got, want)
		}
	}
}
