package expand

import (
	"strings"
	"testing"
)

func TestExpand(t *testing.T) {
	vars := map[string]string{"who": "Ada", "raw": "${who}", "none": ""}
	for in, want := range map[string]string{
		"":                    "",
		"hi ${who}!":          "hi Ada!",
		"${raw}${none}${who}": "${who}Ada",
		"$$${who} costs $5 $": "$Ada costs $5 $",
		"$${who}":             "${who}",
	} {
		if got, err := Expand(in, vars); err != nil || got != want {
			t.Errorf("Expand(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	if _, err := Expand("a ${nobody}", vars); err == nil || !strings.Contains(err.Error(), "nobody") {
		t.Errorf("a missing name gave %v", err)
	}
	if _, err := Expand("a ${who", vars); err == nil {
		t.Error("an open brace gave no error")
	}
}
