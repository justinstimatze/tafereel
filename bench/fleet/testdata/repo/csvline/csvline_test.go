package csvline

import (
	"reflect"
	"testing"
)

func TestCsvline(t *testing.T) {
	for in, want := range map[string][]string{
		"":                  {""},
		"a,b,,c":            {"a", "b", "", "c"},
		` a , b`:            {" a ", " b"},
		`"a,b",c`:           {"a,b", "c"},
		`"say ""hi""",x,""`: {`say "hi"`, "x", ""},
	} {
		if got, err := Split(in); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Split(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{`"open`, `"a"b,c`} {
		if got, err := Split(in); err == nil {
			t.Errorf("Split(%q) = %q, want an error", in, got)
		}
	}
}
