package gate

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// ErrBadCitation: a done-when cites a path or task that does not resolve.
var ErrBadCitation = errors.New("done-when citation does not resolve")

// pathCite splits a cited path from its :line or :line-line and @<sha>, as
// in path:line@<sha>.
var pathCite = regexp.MustCompile(`^(.+?)(?::\d+(?:-\d+)?)?(?:@([0-9a-fA-F]{4,64}))?$`)

// badCitations looks up each typed path: and task: citation in a done-when:
// a path in the code checkout, or in the commit it names (path:line@<sha>),
// and a task, or its short name, in st. It names every one that does not
// resolve, and a home-relative or absolute path, checkout or not. With no checkout, paths pass and note
// says so. Only typed citations are looked up; free text never is.
func (g Gate) badCitations(st *kernel.State, text string) (why []string, note string) {
	unchecked := false
	for _, line := range strings.Split(text, "\n") {
		kind, ref, ok := kernel.Citation(line)
		if !ok {
			continue
		}
		var bad string
		switch kind {
		case "path":
			if p := pathCite.FindStringSubmatch(ref)[1]; strings.HasPrefix(p, "~") || filepath.IsAbs(p) {
				// It names a file on one host: another verifier's home or
				// disk holds something else, or nothing.
				bad = "done-when path " + p + " is outside the checkout: cite it relative to the code root, or as fact:<what> or url:<link> for a file elsewhere"
				break
			}
			if g.CodeRoot == "" {
				unchecked = true
				continue
			}
			m := pathCite.FindStringSubmatch(ref)
			switch {
			case m[2] == "":
				bad = kernel.CheckPath(g.CodeRoot, "done-when", m[1])
			case !kernel.PathAt(g.CodeRoot, m[2], m[1]):
				bad = "done-when path " + m[1] + " is not in commit " + m[2] + " of the checkout"
			}
		case "task":
			if st.Tasks[g.TaskID(ref)] == nil {
				bad = "done-when task " + ref + " is not filed"
			}
		}
		if bad != "" && !slices.Contains(why, bad) {
			why = append(why, bad)
		}
	}
	if unchecked {
		note = "done-when paths not checked: no code checkout given"
	}
	return why, note
}

// ErrUncited: a done-when patch ticks a line verify would refuse, because
// nothing after its claim is a typed citation.
var ErrUncited = errors.New("ticked without a typed citation")

// uncitedTicks names each line text ticks without a typed citation that
// was not already ticked so in was, the section's current text: refused at
// the patch, where the writer can fix it, rather than at verify. A segment
// written loosely is answered with its typed form (kernel.CitationFix).
func uncitedTicks(text, was string) []string {
	before := map[string]bool{}
	for _, l := range strings.Split(was, "\n") {
		before[strings.TrimSpace(l)] = true
	}
	var why []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "- [x]") && !strings.HasPrefix(line, "- [X]") || before[line] {
			continue
		}
		if _, _, ok := kernel.Citation(line); ok {
			continue
		}
		why = append(why, fmt.Sprintf("%q is ticked without a typed citation; %s", line, kernel.CitationFix(line)))
	}
	return why
}
