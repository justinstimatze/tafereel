package gate

import (
	"errors"
	"fmt"
	"maps"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// AppendBatch checks events as Append would, each against the state plus
// the events before it in the batch, and writes them all in one lane write
// or none of them, refusing with every reason at once. Unlike Append it
// does not report what each task missed: it is for bulk writers such as an
// importer, not for an agent weighing a task. A close in a batch is for a
// task that is not queued; a queued one is closed alone with Repo.Close,
// which also releases its ready ref.
func (g Gate) AppendBatch(s kernel.Signer, events []kernel.Event, now int64) ([]string, []string, error) {
	if err := kernel.HoldsKey(g.Auth, s); err != nil {
		return nil, nil, err
	}
	if len(events) == 0 {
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
	queued, err := g.Repo.Queued()
	if err != nil {
		return nil, nil, err
	}
	ov := *st
	ov.Tasks, ov.Spend = maps.Clone(st.Tasks), maps.Clone(st.Spend)
	var notes []string
	var why []error
	out := make([]kernel.Event, len(events))
	for i, e := range events {
		e.V = 1
		refuse := func(err error) { why = append(why, fmt.Errorf("event %d (%s on %s): %w", i, e.Kind, e.Task, err)) }
		if err := e.Validate(); err != nil {
			refuse(err)
			continue
		}
		if err := keyShaped(eventTexts(e)); err != nil {
			refuse(err)
			continue
		}
		if e.Kind == kernel.KindResolve && len(e.Rejects) == 0 {
			if t := ov.Tasks[e.Task]; t != nil {
				for _, c := range t.Contested {
					if c.Section == e.Section && c.Proposed.ID != e.Winner {
						e.Rejects = append(e.Rejects, c.Proposed.ID)
					}
				}
			}
		}
		var objective string
		if t := ov.Tasks[e.Task]; t != nil {
			objective = t.Objective
		}
		if note, err := kernel.CheckEvidenceRef(e, g.CodeRoot, objective, objs[objective].Repos); err != nil {
			refuse(err)
			continue
		} else if note != "" {
			notes = append(notes, note)
		}
		t := ov.Tasks[e.Task]
		switch {
		case e.Kind == kernel.KindFields || e.Kind == kernel.KindAnswer || e.Kind == kernel.KindComment || e.Kind == kernel.KindStatus || e.Kind == kernel.KindUnclose || e.Kind == kernel.KindAsk && e.Check != 0:
			if err := g.checkOn(t, &e, s.Agent, now); err != nil {
				refuse(err)
				continue
			}
		case e.Kind == kernel.KindFile:
			note, err := kernel.CheckFiling(&ov, objs, e, g.CodeRoot)
			if err != nil {
				refuse(err)
				continue
			}
			if note != "" {
				notes = append(notes, note)
			}
		case e.Kind == kernel.KindClose:
			switch {
			case !kernel.MayWrite(g.Auth, s.Agent, kernel.KindClose, now):
				refuse(fmt.Errorf("%w: %s is not a planner, gardener or personal agent", kernel.ErrRole, s.Agent))
				continue
			case t == nil:
				refuse(fmt.Errorf("no task %s", e.Task))
				continue
			case t.Closed != nil || t.Done != nil:
				refuse(fmt.Errorf("%s has ended", e.Task))
				continue
			case queued[e.Task]:
				refuse(fmt.Errorf("%s is queued; close it alone, which releases its ready ref", e.Task))
				continue
			}
			kernel.AfterUnclose(t, &e)
		}
		if kernel.Debits(e.Kind) {
			if err := kernel.CheckBudget(&ov, e); err != nil {
				refuse(err)
				continue
			}
		}
		// What this event does to the checks of the events after it.
		switch e.Kind {
		case kernel.KindFile:
			ov.Tasks[e.Task] = &kernel.Task{ID: e.Task, Objective: e.Objective, FiledBy: s.Agent}
		case kernel.KindStatus:
			c := *t
			c.Status = e.Status
			ov.Tasks[e.Task] = &c
		case kernel.KindClose:
			c := *t
			c.Closed, c.ClosedAs = &kernel.Entry{By: s.Agent, Text: e.Text}, e.Outcome
			ov.Tasks[e.Task] = &c
		case kernel.KindUnclose:
			c := *t
			c.Closed, c.ClosedAs, c.Status = nil, "", e.Status
			ov.Tasks[e.Task] = &c
		}
		if kernel.Debits(e.Kind) {
			obj := e.Objective
			if t := ov.Tasks[e.Task]; t != nil && e.Kind != kernel.KindFile {
				obj = t.Objective
			}
			if sp, ok := ov.Spend[obj]; ok && sp.Budget > 0 {
				sp.Spent++
				ov.Spend[obj] = sp
			}
		}
		out[i] = e
	}
	if len(why) > 0 {
		return nil, notes, errors.Join(why...)
	}
	keys := map[string]string{}
	for _, e := range out {
		if e.Key != "" {
			keys[e.Key] = e.Task
		}
	}
	if err := g.Repo.ReserveKeys(keys); err != nil {
		return nil, nil, err
	}
	ids, err := g.Repo.AppendBatch(s, 0, out, g.at()) // stamped on the gate's clock, as Append is
	return ids, notes, err
}
