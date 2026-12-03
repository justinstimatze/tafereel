package gate

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Landed moves each named task (every open task when none is named) whose
// evidence since its current status cites commits, all of them now on the
// code checkout's main branch, to the workflow's Merged status, so no agent
// has to set it. Evidence from before the status was set does not count: a
// task reopened after its commit merged waits for new work, and so does one
// with a done-when line still unticked: a landed commit can be one step of
// several. It never moves a task back: one at or past Merged in the workflow's order
// stays. A workflow with no active status named Merged, or no code
// checkout, moves nothing. A move the gate refuses (another agent holds the
// task, or the machine has no exit to Merged) is skipped and named.
func (g Gate) Landed(s kernel.Signer, tasks ...string) (moved, skipped []string, err error) {
	defs := kernel.StatusesOf(g.Auth)
	at := slices.IndexFunc(defs, func(d kernel.StatusDef) bool {
		return strings.EqualFold(d.Name, "Merged") && d.Stage == kernel.StageActive
	})
	if at < 0 { // an early exit: with no Merged, every task is at or past it
		return nil, nil, nil
	}
	st, err := g.Read()
	if err != nil {
		return nil, nil, err
	}
	objs, err := g.Repo.Objectives(g.Auth)
	if err != nil {
		return nil, nil, err
	}
	if len(tasks) == 0 {
		for id := range st.Tasks {
			tasks = append(tasks, id)
		}
		sort.Strings(tasks)
	}
	for _, id := range tasks {
		t := st.Tasks[id]
		if t == nil || t.Done != nil || t.Closed != nil {
			continue
		}
		fresh := *t
		fresh.Evidence = nil
		for _, e := range t.Evidence {
			if e.At >= t.StatusAt {
				fresh.Evidence = append(fresh.Evidence, e)
			}
		}
		if !citesCommit(&fresh) || unticked(t) {
			continue
		}
		if slices.IndexFunc(defs, func(d kernel.StatusDef) bool { return strings.EqualFold(d.Name, t.Status) }) >= at {
			continue
		}
		if branch, off, _ := kernel.OffMain(&fresh, g.CodeRoot, objs[t.Objective].Repos); branch == "" || len(off) > 0 {
			continue
		}
		if _, err := g.Append(s, kernel.Event{Kind: kernel.KindStatus, Task: id, Status: defs[at].Name}); err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (%v)", id, err))
			continue
		}
		moved = append(moved, id)
	}
	return moved, skipped, nil
}

// unticked says t's done-when has a line not yet ticked.
func unticked(t *kernel.Task) bool {
	dw := t.Sections["done-when"]
	if dw == nil {
		return false
	}
	for _, line := range strings.Split(dw.Current.Text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "- [ ]") {
			return true
		}
	}
	return false
}
