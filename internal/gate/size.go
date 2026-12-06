package gate

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// ErrTooLong: a filing or patch writes more than a brief can show.
var ErrTooLong = errors.New("too long for a brief")

// ErrTitleSection: a filing or patch writes a section named title, which
// nothing reads.
var ErrTitleSection = errors.New("no title section")

// titleSection refuses a section named title: the backlog, the pulse and a
// Linear issue all take the title from the spec's first line, so such a
// section would be ignored and the spec's prose shown as the title.
func titleSection(e kernel.Event) []string {
	names := []string{e.Section}
	if e.Kind == kernel.KindFile {
		names = names[:0]
		for n := range e.Sections {
			names = append(names, n)
		}
	}
	for _, n := range names {
		if n == "title" {
			return []string{"a task's title is the first line of its spec; put it there and drop the title section"}
		}
	}
	return nil
}

// SectionMax is the most bytes an agent may write to one section: under
// the brief's whole budget, so spec and done-when fit beside the lease and
// evidence. DoneWhenWords is the most words in one done-when line, so each
// stays one checkable claim.
const (
	SectionMax    = view.BriefMax * 3 / 4
	DoneWhenWords = 60
)

// overlong names every section of a filing or patch over SectionMax and
// every done-when line over DoneWhenWords. A section no longer than its
// longest version so far, and a line in any version of it, pass: an agent ticking
// a box in a long imported description, or putting back text a patch cut
// short, makes nothing worse.
func overlong(st *kernel.State, e kernel.Event) []string {
	secs := e.Sections
	if e.Kind == kernel.KindPatch {
		secs = map[string]string{e.Section: e.Text}
	}
	versions := func(name string) []string {
		t := st.Tasks[e.Task]
		if t == nil || t.Sections[name] == nil {
			return nil
		}
		vs := []string{t.Sections[name].Current.Text}
		for _, v := range t.Sections[name].History {
			vs = append(vs, v.Text)
		}
		return vs
	}
	longest := func(name string) int {
		n := 0
		for _, v := range versions(name) {
			n = max(n, len(v))
		}
		return n
	}
	names := make([]string, 0, len(secs))
	for n := range secs {
		names = append(names, n)
	}
	sort.Strings(names)
	var why []string
	for _, n := range names {
		text := secs[n]
		if len(text) > SectionMax && len(text) > longest(n) {
			why = append(why, fmt.Sprintf("section %s is %d bytes, over %d; move detail to a comment or evidence", n, len(text), SectionMax))
		}
		if n != "done-when" {
			continue
		}
		had := map[string]bool{}
		for _, v := range versions(n) {
			for _, l := range strings.Split(v, "\n") {
				had[strings.TrimSpace(l)] = true
			}
		}
		for i, l := range strings.Split(text, "\n") {
			w := strings.Fields(l)
			if len(w) > DoneWhenWords && !had[strings.TrimSpace(l)] {
				why = append(why, fmt.Sprintf("done-when line %d is %d words, over %d; split it: %s ...", i+1, len(w), DoneWhenWords, strings.Join(w[:8], " ")))
			}
		}
	}
	return why
}
