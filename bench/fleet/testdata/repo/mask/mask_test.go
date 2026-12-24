package mask

import "testing"

func TestMask(t *testing.T) {
	for in, want := range map[string]string{
		"ada@example.org":     "a***@example.org",
		"grace@example.org":   "g****@example.org",
		"katherine@nasa.test": "k********@nasa.test",
		"nobody":              "***",
		"@example.org":        "***",
		"":                    "***",
	} {
		if got := Email(in); got != want {
			t.Errorf("Email(%q) = %q, want %q", in, got, want)
		}
	}
}
