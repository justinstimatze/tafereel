package kernel

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

// A dump is a workspace as JSON lines: every object reachable from
// refs/tafereel/ (signed lane commits and their event.json, text stores,
// the policy chain, claims, Done records, objectives), then every ref. Each
// object keeps its exact bytes, so a restore rebuilds the same oids and
// every signature still verifies; each is text when it is valid UTF-8, so
// events and commits read as they are. Only what a ref reaches is dumped,
// so a redacted text, pruned from this clone, is never in it.

// DumpFormat names the first line of a dump.
const DumpFormat = "tafereel.dump/1"

// DumpLine is one line of a dump: the header, an object or a ref.
type DumpLine struct {
	Format string `json:"format,omitempty"` // the header only
	OID    string `json:"oid,omitempty"`
	Type   string `json:"type,omitempty"`   // object: commit, tree or blob
	Text   string `json:"text,omitempty"`   // object: its bytes, when valid UTF-8
	Base64 string `json:"base64,omitempty"` // object: its bytes, otherwise
	Ref    string `json:"ref,omitempty"`    // ref: its name; OID is what it points at
}

// Dump writes the workspace to w and returns how many objects and refs it
// wrote.
func (r Repo) Dump(w io.Writer) (objects, refs int, err error) {
	tips, _, err := r.Tips("refs/tafereel/")
	if err != nil {
		return 0, 0, err
	}
	names := make([]string, 0, len(tips))
	var starts strings.Builder
	for ref, oid := range tips {
		names = append(names, ref)
		starts.WriteString(oid + "\n")
	}
	sort.Strings(names)
	enc := json.NewEncoder(w)
	if err := enc.Encode(DumpLine{Format: DumpFormat}); err != nil {
		return 0, 0, err
	}
	if len(tips) > 0 {
		list, err := r.git(starts.String(), "rev-list", "--objects", "--stdin")
		if err != nil {
			return 0, 0, err
		}
		var oids []string
		for _, l := range strings.Split(strings.TrimSpace(list), "\n") {
			if f := strings.Fields(l); len(f) > 0 {
				oids = append(oids, f[0])
			}
		}
		objs, err := r.readObjects(oids)
		if err != nil {
			return 0, 0, err
		}
		for _, o := range objs {
			line := DumpLine{OID: o.oid, Type: o.typ}
			if utf8.Valid(o.body) {
				line.Text = string(o.body)
			} else {
				line.Base64 = base64.StdEncoding.EncodeToString(o.body)
			}
			if err := enc.Encode(line); err != nil {
				return objects, 0, err
			}
			objects++
		}
	}
	for _, ref := range names {
		if err := enc.Encode(DumpLine{Ref: ref, OID: tips[ref]}); err != nil {
			return objects, refs, err
		}
		refs++
	}
	return objects, refs, nil
}

// Restore reads a dump into a workspace that has nothing under
// refs/tafereel/ yet. Every object is checked against its oid before
// anything is written, and the refs are created in one transaction, so a
// restore lands whole or not at all. It returns the objects and refs
// written.
func (r Repo) Restore(in io.Reader) (objects, refs int, err error) {
	if tips, _, err := r.Tips("refs/tafereel/"); err != nil {
		return 0, 0, err
	} else if len(tips) > 0 {
		return 0, 0, fmt.Errorf("restore: this workspace already has %d refs under refs/tafereel/; restore only into an empty one", len(tips))
	}
	if f, err := r.git("", "rev-parse", "--show-object-format"); err != nil || strings.TrimSpace(f) != "sha1" {
		return 0, 0, fmt.Errorf("restore: needs a repository with SHA-1 object names")
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 1<<30)
	var p pack
	var lines []string
	types := map[string]int{"commit": objCommit, "tree": objTree, "blob": objBlob}
	n := 0
	for sc.Scan() {
		n++
		var l DumpLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return 0, 0, fmt.Errorf("restore: line %d: %w", n, err)
		}
		switch {
		case n == 1:
			if l.Format != DumpFormat {
				return 0, 0, fmt.Errorf("restore: not a %s dump", DumpFormat)
			}
		case l.Ref != "":
			if !tafereelRef(l.Ref) || !oidRe.MatchString(l.OID) {
				return 0, 0, fmt.Errorf("restore: line %d: ref %q to %q is not a tafereel ref", n, l.Ref, l.OID)
			}
			lines = append(lines, "create "+l.Ref+" "+l.OID)
		default:
			typ, ok := types[l.Type]
			if !ok {
				return 0, 0, fmt.Errorf("restore: line %d: object type %q", n, l.Type)
			}
			body := []byte(l.Text)
			if l.Base64 != "" {
				if body, err = base64.StdEncoding.DecodeString(l.Base64); err != nil {
					return 0, 0, fmt.Errorf("restore: line %d: %w", n, err)
				}
			}
			if got := p.add(typ, body); got != l.OID {
				return 0, 0, fmt.Errorf("restore: line %d: object %s hashes to %s; the dump was altered", n, l.OID, got)
			}
			objects++
		}
	}
	if err := sc.Err(); err != nil {
		return 0, 0, err
	}
	if n == 0 {
		return 0, 0, fmt.Errorf("restore: empty input")
	}
	if objects > 0 {
		if _, err := r.git(string(p.bytes()), "index-pack", "--stdin"); err != nil {
			return 0, 0, err
		}
	}
	if len(lines) > 0 {
		if _, err := r.git(strings.Join(lines, "\n")+"\n", "update-ref", "--stdin"); err != nil {
			return objects, 0, fmt.Errorf("restore: %w", err)
		}
	}
	return objects, len(lines), nil
}

// tafereelRef says ref is one name under refs/tafereel/ that git would take
// as written: plain characters only, so no space or newline can add a line
// to the update-ref transaction restore writes, and no component git
// refuses or reads specially.
func tafereelRef(ref string) bool {
	rest, ok := strings.CutPrefix(ref, "refs/tafereel/")
	if !ok || rest == "" || strings.Contains(ref, "..") {
		return false
	}
	for _, c := range ref {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("/._@+-", c)) {
			return false
		}
	}
	for _, part := range strings.Split(rest, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}
