package kernel

import (
	"errors"
	"fmt"
)

// KindRetarget moves a task to another objective; it is defined here, with
// the rest of what a planner shapes the backlog with.
const KindRetarget = "retarget"

// Reprioritize changes a ready task's priority. The ready marker is
// reissued with the old marker's time, so the task keeps its place among
// tasks of equal priority. Only a ready task has a queue position to change;
// a claimed task carries its priority in the lease until it is released.
func (r Repo) Reprioritize(s Signer, task string, priority int, a Auth, now int64) error {
	if err := HoldsKey(a, s); err != nil {
		return err
	}
	if !a.Can(s.Agent, RolePlanner, now) {
		return fmt.Errorf("%w: %s is not a planner", ErrRole, s.Agent)
	}
	return r.reissueReady(s, task, a, func(l *Lease) { l.Priority = priority })
}

// Retarget moves a task to another objective, or to none with "". The event
// is the record and moves what the task's later debits are charged to;
// the ready marker, when there is one, is reissued so claims filtered by
// objective see the move at once. Retargeting spends no budget.
func (r Repo) Retarget(s Signer, task, objective string, a Auth, now int64) error {
	if err := HoldsKey(a, s); err != nil {
		return err
	}
	if objective != "" && !idRe.MatchString(objective) {
		return fmt.Errorf("objective id %q invalid", objective)
	}
	if !a.Can(s.Agent, RolePlanner, now) {
		return fmt.Errorf("%w: %s is not a planner", ErrRole, s.Agent)
	}
	st, _, err := NewReader(r, a).Read()
	if err != nil {
		return err
	}
	if st.Tasks[task] == nil {
		return fmt.Errorf("no task %s", task)
	}
	if _, err := r.Append(s, 0, Event{V: 1, Kind: KindRetarget, Task: task, Objective: objective}, now); err != nil {
		return err
	}
	err = r.reissueReady(s, task, a, func(l *Lease) { l.Objective = objective })
	if errors.Is(err, ErrNotReady) {
		return nil // not queued: the event alone is the move
	}
	return err
}

// reissueReady swaps in an edited copy of the ready marker, conditioned on
// the marker and head this clone read.
func (r Repo) reissueReady(s Signer, task string, a Auth, edit func(*Lease)) error {
	head := r.headOf(task)
	ready := r.resolve(ReadyPrefix + task)
	if ready == "" {
		return fmt.Errorf("%s is not on the ready queue: %w", task, ErrNotReady)
	}
	l, err := r.readLease(ready, a)
	if err != nil {
		return err
	}
	edit(&l)
	m, err := r.marker(s, ready, Lease{Task: task, Objective: l.Objective, Priority: l.Priority, Epoch: l.Epoch,
		State: "ready", EndedBy: l.EndedBy}, l.At)
	if err != nil {
		return err
	}
	if err := r.transact("update "+ReadyPrefix+task+" "+m+" "+ready, moveHead(task, m, head)); err != nil {
		if r.LocalOnly() || errors.Is(err, ErrMoved) {
			return fmt.Errorf("%s moved while reissuing its marker: %w", task, ErrMoved)
		}
		return err
	}
	return nil
}
