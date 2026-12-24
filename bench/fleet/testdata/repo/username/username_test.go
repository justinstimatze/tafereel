package username

import "testing"

func TestUsername(t *testing.T) {
	for name, want := range map[string]bool{
		"ada":                   true,
		"ada_99":                true,
		"administrator":         true,
		"ad":                    false,
		"9lives":                false,
		"has space":             false,
		"abcdefghijklmnopqrstu": false,
		"admin":                 false,
		"root":                  false,
		"Support":               true,
	} {
		if got := Valid(name); got != want {
			t.Errorf("Valid(%q) = %v, want %v", name, got, want)
		}
	}
}
