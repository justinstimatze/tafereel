package kernel

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// An agent that files what someone already filed, in tafereel or in the
// Linear it mirrors, sends a second worker after the same work and, during
// the overlap, puts a second ticket in Linear. Alike names the open tasks
// whose titles say nearly the same thing, so a filing can be stopped while
// it is still a question.

// alikeAt is the share of the shorter title's words the two must share. On a
// real workspace a known duplicate pair scored 0.9, and about 3% of open
// tasks matched another at 0.8.
const (
	alikeAt    = 0.8
	alikeWords = 4 // and at least this many, so short titles do not trip
)

var (
	wordRe   = regexp.MustCompile(`[a-z0-9]+`)
	stopword = map[string]bool{}
)

func init() {
	for _, w := range strings.Fields("the and for with without from not does into than then only one two can when after before about over under this that its are was") {
		stopword[w] = true
	}
}

// titleWords is a title's content words, lowercased, with a plural or
// tense ending cut.
func titleWords(title string) map[string]bool {
	out := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(title), -1) {
		if len(w) < 3 || stopword[w] {
			continue
		}
		for _, suf := range []string{"ing", "es", "ed", "s"} {
			if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 3 {
				w = w[:len(w)-len(suf)]
				break
			}
		}
		out[w] = true
	}
	return out
}

// Title is a task's title: the first line of its spec.
func Title(spec string) string {
	t, _, _ := strings.Cut(strings.TrimSpace(spec), "\n")
	return strings.TrimSpace(t)
}

// Alike is each open task in st, other than those named in except, whose
// title says nearly what title says, as a reason a filing is refused.
func Alike(st *State, title string, except []string) []string {
	want := titleWords(title)
	var out []string
	for _, id := range slices.Sorted(maps.Keys(st.Tasks)) {
		t := st.Tasks[id]
		if t.Done != nil || t.Closed != nil || slices.Contains(except, id) || t.Sections["spec"] == nil {
			continue
		}
		have := titleWords(Title(t.Sections["spec"].Current.Text))
		shared := 0
		for w := range want {
			if have[w] {
				shared++
			}
		}
		if shared >= alikeWords && float64(shared) >= alikeAt*float64(min(len(want), len(have))) {
			name := id
			if t.Key != "" {
				name = t.Key
			}
			out = append(out, fmt.Sprintf("it looks like %s, still open: %q; if this is other work, file it again with related set to %s alone (task ids only; say why in spec)", name, Title(t.Sections["spec"].Current.Text), id))
		}
	}
	return out
}
