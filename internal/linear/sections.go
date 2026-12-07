package linear

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Under linear-strict the description is the ticket: its Done when is what
// a verifier closes on. So a section an agent changes in tafereel goes back
// into the description, as a patch on the lines that section came from,
// leaving every other line exactly as a person wrote it.

// described are the sections that come from the description (Sections).
func described(name string) bool {
	if name == "spec" {
		return true
	}
	for _, s := range strictSections {
		if s == name {
			return true
		}
	}
	return false
}

// headingOf is the linear-strict heading a section is written under when
// the description has none for it yet.
var headingOf = map[string]string{"done-when": "Done when", "observed": "Observed", "cause": "Cause", "fix": "Fix", "open-questions": "Open questions"}

// pushedKey names, in the cursor file, the section version a push last wrote
// into the issue's description.
func pushedKey(task, section string) string { return "section " + task + " " + section }

// waitingKey names, in the cursor file, an issue a push of team left
// waiting for the import to read its description again. Linear does not
// always move updatedAt past the import's cursor when a description
// changes, so the import fetches these by id instead of trusting the cursor.
func waitingKey(team, issue string) string { return "waiting " + team + " " + issue }

// LoadPushed reads which section versions pushes wrote into Linear.
func LoadPushed(r kernel.Repo) (map[string]string, error) {
	m, err := loadCursors(r)
	out := map[string]string{}
	for k, v := range m {
		if strings.HasPrefix(k, "section ") || strings.HasPrefix(k, "created ") {
			out[k] = v
		}
	}
	return out, err
}

// SavePushed records section versions a push wrote into Linear.
func SavePushed(r kernel.Repo, pushed map[string]string) error {
	for k, v := range pushed {
		if err := SaveCursor(r, k, v); err != nil {
			return err
		}
	}
	return nil
}

// inLinear is the version of t's section that Linear's description holds:
// the newest the importer read from it, or the one a push wrote there since,
// whichever comes later in the section's chain. The importer's open contest
// is never in the chain and is newer than the version it was built on, so it
// stands: comparing Linear against the pushed version instead would propose
// the same text again on every import.
func inLinear(t *kernel.Task, name, importer string, pushed map[string]string) (kernel.Version, bool) {
	v, ok := lastBy(t, name, importer)
	id := pushed[pushedKey(t.ID, name)]
	s := t.Sections[name]
	if id == "" || s == nil {
		return v, ok
	}
	chain := append(append([]kernel.Version{}, s.History...), s.Current)
	at := -1
	for i, c := range chain {
		if c.ID == v.ID {
			at = i
		}
	}
	if ok && at < 0 {
		return v, ok
	}
	for i, c := range chain {
		if c.ID == id && i > at {
			return c, true
		}
	}
	return v, ok
}

// descHash is the hash the import records for what it read of an issue.
func descHash(title, desc string) string {
	h := sha256.Sum256([]byte(title + "\n" + desc))
	return "sha256:" + hex.EncodeToString(h[:])
}

// importedHash is the description hash in t's source as importer last
// wrote it: its own last word, an open contest included, never another
// writer's text, which carries no hash of what Linear holds.
func importedHash(t *kernel.Task, importer string) string {
	if v, ok := lastBy(t, "source", importer); ok {
		for _, l := range strings.Split(v.Text, "\n") {
			if h, ok := strings.CutPrefix(l, "hash "); ok {
				return strings.TrimSpace(h)
			}
		}
	}
	return ""
}

// place rewrites desc so that section name reads now where it read was,
// touching only the lines that differ, each kept at its old indentation; a
// section the description lacks is added at the end under its heading. ok
// is false when the change cannot be placed so that the import would read
// back exactly now for that section and every other section unchanged.
func place(title, desc, name, was, now string) (string, bool) {
	if name == "spec" && !(shortened(title, was) && shortened(title, now)) {
		// A title Linear took whole is not in the description: patch the body.
		// One cut short is, as the description's first line, so the spec's
		// lines are all there to patch as they are.
		var ok bool
		if was, ok = specBody(title, was); !ok {
			return "", false
		}
		if now, ok = specBody(title, now); !ok {
			return "", false // a new title is not the description's to change
		}
	}
	d := strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n")
	o, n := splitLines(was), splitLines(now)
	var out []string
	if len(o) == 0 && name == "spec" {
		// A spec that was only a title gains a body: it leads the description,
		// where the import reads a spec's body.
		out = append([]string{}, n...)
		if strings.TrimSpace(desc) != "" {
			out = append(append(out, ""), d...)
		}
	} else if len(o) == 0 {
		out = append(append([]string{}, d...), "", "## "+headingOf[name])
		out = append(out, n...)
		if headingOf[name] == "" {
			return "", false
		}
	} else {
		// Each line of was, in order, at its line in desc.
		at := make([]int, len(o))
		j := 0
		for i, l := range o {
			for j < len(d) && !sameLine(d[j], l) {
				j++
			}
			if j == len(d) {
				return "", false
			}
			at[i], j = j, j+1
		}
		drop := map[int]bool{}
		after := map[int][]string{} // lines to add after desc line k; -1 before the first
		indent := func(k int) string { return d[k][:len(d[k])-len(strings.TrimLeft(d[k], " \t"))] }
		last, prev := -1, at[0]-1
		for _, op := range diff(o, n) {
			switch op.kind {
			case '=':
				last, prev = op.i, at[op.i]
			case '-':
				drop[at[op.i]] = true
				last, prev = op.i, at[op.i]
			case '+':
				pad := ""
				if last >= 0 {
					pad = indent(at[last])
				} else {
					pad = indent(at[0])
				}
				after[prev] = append(after[prev], pad+strings.TrimLeft(n[op.j], " \t"))
			}
		}
		out = append(out, after[-1]...)
		for k, l := range d {
			if !drop[k] {
				out = append(out, l)
			}
			out = append(out, after[k]...)
		}
	}
	nd := strings.Join(out, "\n")
	before, got := Sections(Issue{Title: title, Description: desc}), Sections(Issue{Title: title, Description: nd})
	want := maps.Clone(before)
	want[name] = Sections(Issue{Title: title, Description: "## " + headingOf[name] + "\n" + now})[name]
	if name == "spec" {
		want[name] = Sections(Issue{Title: title, Description: now})["spec"]
	}
	delete(got, "source") // its hash is of the description, which changed
	delete(want, "source")
	if len(got) != len(want) {
		return "", false
	}
	for k, w := range want {
		if g, ok := got[k]; !ok || !same(k, g, w) {
			return "", false
		}
	}
	return nd, true
}

// sameLine says a description line is l as the import reads it: Linear
// stores a pushed line with its punctuation escaped and its ticks in
// capitals, and that line is still the one to patch.
func sameLine(d, l string) bool {
	return unmark(ticks.Replace(strings.TrimSpace(d))) == unmark(ticks.Replace(strings.TrimSpace(l)))
}

// specBody is a spec's text after its title line, which must be title.
func specBody(title, spec string) (string, bool) {
	first, rest, _ := strings.Cut(spec, "\n")
	if strings.TrimSpace(first) != strings.TrimSpace(title) {
		return "", false
	}
	return strings.TrimLeft(rest, "\n"), true
}

func splitLines(s string) []string {
	s = strings.TrimRight(normalize(s), "\n")
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// edit is one step of a line diff: '=' keeps o[i], '-' drops o[i], '+'
// adds n[j].
type edit struct {
	kind byte
	i, j int
}

// diff is the shortest line edit from o to n (longest common subsequence;
// sections are short).
func diff(o, n []string) []edit {
	eq := func(a, b string) bool { return strings.TrimSpace(a) == strings.TrimSpace(b) }
	l := make([][]int, len(o)+1)
	for i := range l {
		l[i] = make([]int, len(n)+1)
	}
	for i := len(o) - 1; i >= 0; i-- {
		for j := len(n) - 1; j >= 0; j-- {
			if eq(o[i], n[j]) {
				l[i][j] = l[i+1][j+1] + 1
			} else {
				l[i][j] = max(l[i+1][j], l[i][j+1])
			}
		}
	}
	var out []edit
	i, j := 0, 0
	for i < len(o) || j < len(n) {
		switch {
		case i < len(o) && j < len(n) && eq(o[i], n[j]):
			out = append(out, edit{'=', i, j})
			i, j = i+1, j+1
		case i < len(o) && (j == len(n) || l[i+1][j] >= l[i][j+1]):
			out = append(out, edit{'-', i, j})
			i++
		default:
			out = append(out, edit{'+', i, j})
			j++
		}
	}
	return out
}
