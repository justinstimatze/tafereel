package kernel

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// TangleRefs are the refs a tangle check reads and keeps as its cursor:
// live claims, and the heads that keep a claim after its release.
var TangleRefs = []string{ClaimPrefix, HeadPrefix}

// Tangle is two leases held by different fleets (a fleet is one person's
// agents: their Principal) that declared a scope in
// common: the semantic things (a route, a table, a public function) both
// plans will touch, so the fleets settle it before both change them.
type Tangle struct {
	A, B   Lease
	Scopes []string
	// Conflict is the files the two tasks' newest cited commits conflict
	// in, by git merge-tree in the code checkout (MergeConflict); nil when
	// they merge cleanly or the probe is unavailable.
	Conflict []string
}

// key names a tangle by each side's task and epoch: a renew keeps it, a new
// claim on either task makes a new one.
func (t Tangle) key() string {
	return fmt.Sprintf("%s#%d|%s#%d", t.A.Task, t.A.Epoch, t.B.Task, t.B.Epoch)
}

// Tangles pairs leases held by different fleets whose scopes overlap,
// ordered by task so A.Task < B.Task and the result is deterministic.
func Tangles(ls []Lease) []Tangle {
	sort.Slice(ls, func(i, j int) bool { return ls[i].Task < ls[j].Task })
	var out []Tangle
	for i := range ls {
		for j := i + 1; j < len(ls); j++ {
			a, b := ls[i], ls[j]
			if a.State != "claimed" || b.State != "claimed" || Principal(a.Holder) == Principal(b.Holder) {
				continue
			}
			var shared []string
			for _, s := range a.Scopes {
				for _, t := range b.Scopes {
					if s == t {
						shared = append(shared, s)
					}
				}
			}
			if len(shared) > 0 {
				out = append(out, Tangle{A: a, B: b, Scopes: shared})
			}
		}
	}
	return out
}

// NewTangles is what a pulse raises: the tangles among the claims in now
// that involve fleet and were not already among the claims in old, each
// once. Claims in now count only while unexpired at at; old ones count
// however old, so a renew, which changes the claim's oid but not its
// epoch, raises nothing. A claim that came and went between old and now
// (a release deletes its claim ref, but its task's head keeps it) counts
// against a live lease it overlapped in time, so a fleet whose side ended
// first still reaches the other. It reads no object unless a claim or head
// ref moved.
func (r Repo) NewTangles(old, now map[string]string, fleet string, keys Auth, at int64) ([]Tangle, error) {
	moved := false
	for ref, oid := range now {
		if (strings.HasPrefix(ref, ClaimPrefix) || strings.HasPrefix(ref, HeadPrefix)) && old[ref] != oid {
			moved = true
		}
	}
	if !moved {
		return nil, nil
	}
	read := func(tips map[string]string, live bool) ([]Lease, error) {
		var oids []string
		for ref, oid := range tips {
			if strings.HasPrefix(ref, ClaimPrefix) {
				oids = append(oids, oid)
			}
		}
		sort.Strings(oids)
		objs, err := r.readObjects(oids)
		if err != nil {
			return nil, err
		}
		seen := r.verified()
		defer seen.save()
		var ls []Lease
		for _, obj := range objs {
			if l, err := leaseFrom(obj, keys, seen); err == nil && (!live || l.Expires > at) {
				ls = append(ls, l)
			}
		}
		return ls, nil
	}
	was, err := read(old, false)
	if err != nil {
		return nil, err
	}
	is, err := read(now, true)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, t := range Tangles(was) {
		known[t.key()] = true
	}
	var out []Tangle
	for _, t := range Tangles(is) {
		if !known[t.key()] && (Principal(t.A.Holder) == fleet || Principal(t.B.Holder) == fleet) {
			out = append(out, t)
		}
	}
	gone, err := r.passed(old, now, keys)
	if err != nil || len(gone) == 0 {
		return out, err
	}
	for _, l := range is {
		h, err := r.History(l.Task, keys)
		if err != nil {
			return nil, err
		}
		for _, g := range gone {
			if g.Expires <= h[l.Epoch].Start {
				continue // it ended before this lease began
			}
			for _, t := range Tangles([]Lease{l, g}) {
				if !known[t.key()] && (Principal(t.A.Holder) == fleet || Principal(t.B.Holder) == fleet) {
					out = append(out, t)
				}
			}
		}
	}
	return out, nil
}

// passed is each claim that a task's head shows between old and now, with
// Expires cut to when a later marker (a release, a reap, Done) ended it. A
// claim no marker ended is cut to 0, so it overlaps nothing: a live one is
// read from its claim ref, and a lapsed one raises none. It walks only
// heads that moved and stops where old left them; a head old never saw is
// not walked, so a first check reads no history.
func (r Repo) passed(old, now map[string]string, keys Auth) ([]Lease, error) {
	var out []Lease
	seen := r.verified()
	defer seen.save()
	for ref, oid := range now {
		stop, ok := old[ref]
		if !strings.HasPrefix(ref, HeadPrefix) || !ok || stop == oid {
			continue
		}
		var end int64
		got := map[int]bool{}
		for oid != "" && oid != stop {
			objs, err := r.readObjects([]string{oid})
			if err != nil {
				return nil, err
			}
			l, err := leaseFrom(objs[0], keys, seen)
			if err != nil {
				return nil, err
			}
			if l.State != "claimed" {
				end = l.At
			} else if !got[l.Epoch] {
				got[l.Epoch] = true
				l.Expires = min(l.Expires, end)
				out = append(out, l)
			}
			_, _, _, oid = sshsig.SplitCommit(objs[0].body)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Task < out[j].Task })
	return out, nil
}

// NewestCommit is the commit t's newest evidence cites, "" if none does.
func NewestCommit(t *Task) string {
	for i := len(t.Evidence) - 1; i >= 0; i-- {
		if oid, ok := strings.CutPrefix(t.Evidence[i].Ref, "commit:"); ok && oid != "" {
			return oid
		}
	}
	return ""
}

// MergeConflict says whether commits a and b would conflict if merged, by
// git merge-tree --write-tree in the first code checkout under codeRoot
// holding both: the files they conflict in, and probed true. A clean merge
// is probed with no files. With no checkout, a commit none holds or a git
// too old for --write-tree, probed is false: the probe is unavailable,
// never a conflict. It writes objects to that checkout but moves no ref.
func MergeConflict(codeRoot, a, b string) (files []string, probed bool) {
	if a == "" || b == "" {
		return nil, false
	}
	for _, root := range Roots(codeRoot) {
		has := func(oid string) bool {
			_, err := (Repo{Dir: root}).git("", "cat-file", "-e", oid+"^{commit}")
			return err == nil
		}
		if !has(a) || !has(b) {
			continue
		}
		cmd := exec.Command("git", "merge-tree", "--write-tree", "--name-only", "--no-messages", a, b)
		cmd.Dir = root
		cmd.Env = append(Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		var out bytes.Buffer
		cmd.Stdout = &out
		err := cmd.Run()
		var exit *exec.ExitError
		switch {
		case err == nil:
			return nil, true
		case errors.As(err, &exit) && exit.ExitCode() == 1:
			// The first line is the merged tree; each one after names a
			// conflicted file.
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			for _, l := range lines[1:] {
				if l = strings.TrimSpace(l); l != "" {
					files = append(files, l)
				}
			}
			return files, true
		}
		return nil, false
	}
	return nil, false
}
