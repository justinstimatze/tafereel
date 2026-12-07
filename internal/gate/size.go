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

// ErrNoBase: a patch that adds lines names no version of its section.
var ErrNoBase = errors.New("no such base")

// ErrCut: a patch cuts a long section to a small part of its length without
// saying it means to.
var ErrCut = errors.New("cuts the section short")

// CutLines and CutFraction bound a patch that shrinks a section: one of at
// least CutLines lines cut to under 1/CutFraction of its bytes is refused
// unless the writer passes shrink. A patch replaces the whole section, and an
// agent that sent only the line it meant to add has cut the rest.
const (
	CutLines    = 8
	CutFraction = 4
)

// cut names a patch that cuts its section short, with the sizes.
func cut(st *kernel.State, e kernel.Event) []string {
	t := st.Tasks[e.Task]
	if e.Kind != kernel.KindPatch || t == nil || t.Sections[e.Section] == nil {
		return nil
	}
	was := t.Sections[e.Section].Current.Text
	n := len(strings.Split(strings.TrimSpace(was), "\n"))
	if n < CutLines || len(e.Text)*CutFraction >= len(was) {
		return nil
	}
	return []string{fmt.Sprintf("patch cuts section %s from %d lines (%d bytes) to %d lines (%d bytes); a patch replaces the whole section: send its full text, add lines with append, or pass shrink to mean the cut",
		e.Section, n, len(was), len(strings.Split(strings.TrimSpace(e.Text), "\n")), len(e.Text))}
}

// added is a patch's text put after the section's text at the patch's base,
// for a patch that adds lines: the base check stays the patch's own, so a
// base that is no longer current lands contested as any patch would.
func added(st *kernel.State, e kernel.Event) (string, error) {
	var sec *kernel.Section
	if t := st.Tasks[e.Task]; t != nil {
		sec = t.Sections[e.Section]
	}
	if sec == nil && e.Base == "" {
		return e.Text, nil
	}
	if sec != nil {
		for _, v := range append([]kernel.Version{sec.Current}, sec.History...) {
			if v.ID == e.Base {
				return strings.TrimRight(v.Text, "\n") + "\n" + e.Text, nil
			}
		}
	}
	return "", fmt.Errorf("%w: append adds to the version you read; %q is no version of section %s, so read the brief and pass its version id as base", ErrNoBase, e.Base, e.Section)
}
