package slug

import "testing"

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"":                           "",
		"Hello, World!":              "hello-world",
		"  --Don't  panic--  ":       "dont-panic",
		"Version 2.0 (beta)":         "version-2-0-beta",
		"\u00c9t\u00e9 \u00e0 Paris": "\u00e9t\u00e9-\u00e0-paris",
		"!!!":                        "",
	} {
		if got := Make(in); got != want {
			t.Errorf("Make(%q) = %q, want %q", in, got, want)
		}
	}
}
