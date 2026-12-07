package gate

import (
	"fmt"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// SetStatus moves a task to a named status from the workspace's workflow.
// The name's stage decides what that means: an open or active status is a
// status event; a done one is a verify, with all its checks; a closed one
// is a close recording that status's outcome, and needs a reason.
func (g Gate) SetStatus(s kernel.Signer, task, name, reason string, now int64) (Written, error) {
	defs := kernel.StatusesOf(g.Auth)
	d, ok := kernel.FindStatus(defs, name)
	if !ok {
		return Written{}, fmt.Errorf("no status %q in this workspace: %s", name, kernel.StatusNames(defs))
	}
	switch d.Stage {
	case kernel.StageDone:
		var w Written
		note, err := g.Verify(s, task, now, false)
		if note != "" {
			w.addNote(note)
		}
		return w, err
	case kernel.StageClosed:
		if strings.TrimSpace(reason) == "" {
			return Written{}, fmt.Errorf("%s ends the task: give the reason, which is kept in the record", d.Name)
		}
		return Written{}, g.Repo.Close(s, task, d.Outcome, reason, g.Auth, now)
	}
	return g.Append(s, kernel.Event{Kind: kernel.KindStatus, Task: task, Status: d.Name})
}

// checkStatus refuses a status event the workflow does not allow: a name
// the workspace lacks, one only verify or close may reach, or a move the
// machine has no exit for from where t stands. Append and AppendBatch both
// run it, so a status written either way meets the same refusals.
func (g Gate) checkStatus(t *kernel.Task, e *kernel.Event, agent string, now int64) error {
	defs := kernel.StatusesOf(g.Auth)
	d, err := kernel.CheckStatus(defs, e.Status)
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("no task %s", e.Task)
	}
	return kernel.CheckMove(defs, kernel.CurrentStatus(defs, t), kernel.Named(d.Name), func(r string) bool { return g.Auth == nil || g.Auth.Can(agent, r, now) })
}

// Unclaimed undoes the claim's move when the agent hands the task back: a
// task its holder moved from an open status into an active one, and that
// nothing moved since, goes back to that open status, so a tracker mirroring
// it stops reading In Progress. A task the agent moved on, to review say,
// keeps its status, and so does one whose done-when is all ticked and
// cited: its work is finished and waits for a check, not to be started
// again.
func (g Gate) Unclaimed(s kernel.Signer, task string) error {
	defs := kernel.StatusesOf(g.Auth)
	st, err := g.Read()
	if err != nil {
		return err
	}
	t := st.Tasks[task]
	if t == nil || t.StatusBy != s.Agent || kernel.Checking(t) {
		return nil
	}
	cur, ok := kernel.FindStatus(defs, t.Status)
	before := t.StatusWas
	if before == "" && len(defs) > 0 {
		before = kernel.CurrentStatus(defs, &kernel.Task{}) // no status before the claim: where a task starts
	}
	was, wok := kernel.FindStatus(defs, before)
	if !ok || !wok || cur.Stage != kernel.StageActive || was.Stage != kernel.StageOpen {
		return nil
	}
	_, err = g.Append(s, kernel.Event{Kind: kernel.KindStatus, Task: task, Status: was.Name})
	return err
}

// Claimed moves a task the agent just claimed into work, as claiming does
// in Linear: from an open status it takes the first exit (by event name)
// into an active status that the agent may take, or, in a workflow
// without exits, the first active status. A task already active or past
// it is left alone. It returns the status the task moved to, or "".
func (g Gate) Claimed(s kernel.Signer, l kernel.Lease, now int64) (string, error) {
	defs := kernel.StatusesOf(g.Auth)
	st, err := g.Read()
	if err != nil {
		return "", err
	}
	t := st.Tasks[l.Task]
	if t == nil {
		return "", nil
	}
	cur, ok := kernel.FindStatus(defs, kernel.CurrentStatus(defs, t))
	if !ok || cur.Stage != kernel.StageOpen {
		return "", nil
	}
	can := func(r string) bool { return g.Auth.Can(s.Agent, r, now) }
	to := ""
	for _, d := range defs {
		if d.Stage == kernel.StageActive && kernel.CheckMove(defs, cur.Name, kernel.Named(d.Name), can) == nil {
			to = d.Name
			break
		}
	}
	if to == "" {
		return "", nil
	}
	_, err = g.Append(s, kernel.Event{Kind: kernel.KindStatus, Task: l.Task, Status: to, Fence: l.Epoch})
	return to, err
}
