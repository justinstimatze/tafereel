package view

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// SearchMax caps a search's answer, in bytes: under 1k tokens, as the backlog.
const SearchMax = 2700

// Search finds the tasks whose title, short name, sections or comments hold
// the query's words, case-insensitively: every task the state holds, open or
// finished. A task ranks by how many of the words it holds anywhere, then by
// newest activity, then by id, so the same state and query give the same
// bytes. Each line names where the most words matched, with an excerpt
// around the first of them; what the cap cuts is named after omitted:.
func Search(st *kernel.State, query string, max int) Rendered {
	var terms []string
	for _, w := range strings.Fields(lower(query)) {
		if !slices.Contains(terms, w) {
			terms = append(terms, w)
		}
	}
	if len(terms) == 0 {
		return Rendered{Text: "tafereel search: give one or more words to look for\n"}
	}
	type hit struct {
		t     *kernel.Task
		n     int
		where string
		text  string
	}
	var hits []hit
	for _, t := range st.Tasks {
		places := [][2]string{{"title", strings.TrimSpace(t.Key + " " + TitleOf(t))}}
		names := make([]string, 0, len(t.Sections))
		for n := range t.Sections {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			places = append(places, [2]string{n, t.Sections[n].Current.Text})
		}
		for _, c := range t.Comments {
			places = append(places, [2]string{"comment by " + c.By, c.Text})
		}
		found := map[string]bool{}
		best, bestN := -1, 0
		for i, p := range places {
			low, n := lower(p[1]), 0
			for _, w := range terms {
				if strings.Contains(low, w) {
					found[w], n = true, n+1
				}
			}
			if n > bestN {
				best, bestN = i, n
			}
		}
		if best < 0 {
			continue
		}
		hits = append(hits, hit{t, len(found), places[best][0], places[best][1]})
	}
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.n != b.n {
			return a.n > b.n
		}
		if a.t.LastAt != b.t.LastAt {
			return a.t.LastAt > b.t.LastAt
		}
		return a.t.ID < b.t.ID
	})
	blocks := []block{{head: fmt.Sprintf("tafereel search %q: %d tasks match, most words first, then newest activity", strings.Join(terms, " "), len(hits))}}
	for i, h := range hits {
		name := h.t.ID
		if h.t.Key != "" {
			name += " " + h.t.Key
		}
		blocks = append(blocks, block{group: "matches", prio: i,
			head: fmt.Sprintf("%s %s · %d of %d words · %s · in %s: %s", name, searchState(h.t), h.n, len(terms), oneLine(TitleOf(h.t)), h.where, excerpt(h.text, terms))})
	}
	return assemble(blocks, max, "")
}

// searchState is a task's place in its life, for a search line.
func searchState(t *kernel.Task) string {
	switch {
	case t.Done != nil:
		return "done"
	case t.Closed != nil:
		return "closed as " + t.ClosedAs
	case kernel.Hold(t) != nil:
		return "held"
	}
	return "open"
}

// excerpt is text on one line around the first of terms it holds, at most
// about 120 characters.
func excerpt(text string, terms []string) string {
	flat := strings.Join(strings.Fields(text), " ")
	r, low, at := []rune(flat), lower(flat), utf8.RuneCountInString(flat)
	for _, w := range terms {
		if i := strings.Index(low, w); i >= 0 {
			at = min(at, utf8.RuneCountInString(low[:i]))
		}
	}
	start, pre := at-40, "…"
	if start <= 0 {
		start, pre = 0, ""
	}
	end, post := min(start+120, len(r)), "…"
	if end == len(r) {
		post = ""
	}
	return pre + string(r[start:end]) + post
}

// lower is s in lower case rune for rune, so a rune index in one is a rune
// index in the other.
func lower(s string) string { return strings.Map(unicode.ToLower, s) }
