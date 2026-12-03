package kernel

import (
	"maps"
	"strings"
)

// Refold returns prev with the tasks in touched folded again from evs,
// which must hold every event on those tasks, each with Parent set to the
// nearest earlier event of the same task in its lane ("" for none). The
// other tasks are carried over as they are. It is the full fold's answer
// whenever ok is true; it says false, and folds nothing, where the answer
// could depend on tasks it did not fold: a budgeted objective that the
// touched tasks write to (each task's objective is named by one of its own
// events, all in evs), or a short name one of them shares with another
// task, touched or not. Activity is left out; a full fold has it.
func Refold(prev *State, touched map[string]bool, evs []Recorded, o Opts) (*State, bool) {
	keys := map[string]bool{}
	namedBy := map[string]string{} // short name -> the touched task naming it
	var mine []Recorded
	budgeted := func(obj string) bool { return o.Objectives[obj].Budget > 0 }
	for _, e := range evs {
		if !touched[e.Task] {
			continue
		}
		mine = append(mine, e)
		if e.Key != "" {
			if by, ok := namedBy[e.Key]; ok && by != e.Task {
				return nil, false // two touched tasks name it: the first across tasks wins
			}
			keys[e.Key], namedBy[e.Key] = true, e.Task
		}
		if budgeted(e.Objective) {
			return nil, false
		}
	}
	for k, id := range prev.Keys {
		if keys[k] && !touched[id] {
			return nil, false
		}
	}
	st := &State{Tasks: make(map[string]*Task, len(prev.Tasks)), Keys: map[string]string{},
		Spend: prev.Spend, Focus: prev.Focus, WIP: prev.WIP, Owners: prev.Owners, Decisions: prev.Decisions, OpenOnly: prev.OpenOnly, Finished: prev.Finished}
	for id, t := range prev.Tasks {
		if !touched[id] {
			st.Tasks[id] = t
		}
	}
	for k, id := range prev.Keys {
		if !touched[id] {
			st.Keys[k] = id
		}
	}
	for _, or := range prev.Orphans {
		if touched[or.Task] {
			continue
		}
		for k := range keys { // a key another task lost to a touched one
			if strings.HasPrefix(or.Reason, "key "+k+" ") {
				return nil, false
			}
		}
		st.Orphans = append(st.Orphans, or)
	}
	foldInto(st, mine, o)
	applyDone(st, o, touched)
	return st, true
}

// Slim is a finished task without what only a read of that task itself
// shows: its evidence, handoffs, comments, contests, redactions, fenced
// events, every section's history and every section but its title line and
// done-when. Partial says so; a reader folds the task whole again
// before showing it.
func (t *Task) Slim() *Task {
	s := *t
	s.Partial = true
	s.Sections = map[string]*Section{}
	if sp := t.Sections["spec"]; sp != nil {
		c := sp.Current
		c.Text = strings.Clone(Title(c.Text)) // a copy, so the spec it is cut from goes
		s.Sections["spec"] = &Section{Current: c}
	}
	if dw := t.Sections["done-when"]; dw != nil {
		s.Sections["done-when"] = &Section{Current: dw.Current}
	}
	s.Contested, s.Evidence, s.Handoffs, s.Rejected, s.Comments, s.Redactions, s.Fenced = nil, nil, nil, nil, nil, nil, nil
	return &s
}

// Slimmed is st with every finished task Slim and no Activity: what a
// long-running reader holds between refolds.
func (st *State) Slimmed() *State {
	s := *st
	s.Tasks = make(map[string]*Task, len(st.Tasks))
	for id, t := range st.Tasks {
		if t.IsFinished() && !t.Partial {
			t = t.Slim()
		}
		s.Tasks[id] = t
	}
	s.Keys = maps.Clone(st.Keys)
	s.Activity = nil
	return &s
}
