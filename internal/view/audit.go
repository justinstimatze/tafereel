package view

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// AuditSample draws up to n of the tasks marked Done in [since, until) for
// auditor to check again: never one it verified or held, so the second
// check is independent of the first. The draw orders the candidates by a
// hash of seed and task id, so the same seed over the same tasks draws the
// same sample, and nobody can steer a task out of it without changing the
// seed everyone can read. Every verifier with a verdict in the window has
// its first task in that order drawn before any verifier has a second, so
// one that passed few tasks is still checked; past that floor the order is
// the hash's, which reaches each verifier in proportion to its verdicts.
// Nothing self-reported enters it.
func AuditSample(st *kernel.State, fences map[string]map[int]kernel.Tenure, since, until int64, n int, seed, auditor string) []string {
	var pool []string
	for id, t := range st.Tasks {
		if t.Done == nil || t.Done.At < since || t.Done.At >= until || t.Done.By == auditor {
			continue
		}
		held := false
		for _, ten := range fences[id] {
			held = held || ten.Holder == auditor
		}
		if !held {
			pool = append(pool, id)
		}
	}
	key := func(id string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(seed+"\x00"+id))) }
	sort.Slice(pool, func(i, j int) bool { return key(pool[i]) < key(pool[j]) })
	var first, rest []string
	seen := map[string]bool{}
	for _, id := range pool {
		if by := st.Tasks[id].Done.By; !seen[by] {
			seen[by] = true
			first = append(first, id)
		} else {
			rest = append(rest, id)
		}
	}
	pool = append(first, rest...)
	return pool[:min(n, len(pool))]
}

// AuditText is a sample in a few lines: each task with who verified it.
func AuditText(st *kernel.State, sample []string, seed string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "audit sample (seed %q): %d task(s)\n", seed, len(sample))
	for _, id := range sample {
		fmt.Fprintf(&b, "%s verified by %s\n", id, st.Tasks[id].Done.By)
	}
	if len(sample) > 0 {
		b.WriteString("check each against its done-when; `tafereel reopen -task <id> -text <why>` for one that fails\n")
	}
	return b.String()
}
