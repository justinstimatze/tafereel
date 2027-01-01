package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Gap is something a system can see is wrong, as an adapter reports it. Its
// Source names it stably, "<adapter>:<what>@<where>", e.g. "check:ci@3f2a9c1";
// two fleets that see the same gap report the same Source.
type Gap struct {
	Source    string
	Title     string
	Body      string
	Objective string
	Priority  int
}

// DerivedID is the task id for a gap: a hash of its source, so every fleet
// that sees the gap derives the same task and they meet at its claim ref
// instead of filing twice.
func DerivedID(source string) string {
	h := sha256.Sum256([]byte(source))
	return "d-" + hex.EncodeToString(h[:12])
}

// derivedEvent is the filing for a gap. It is a function of the gap alone,
// so two fleets' filings of one gap are interchangeable.
func derivedEvent(g Gap) Event {
	return Event{V: 1, Kind: KindFile, Task: DerivedID(g.Source), Objective: g.Objective, Source: g.Source,
		Sections: map[string]string{
			"spec":      strings.TrimSpace(g.Title + "\n\n" + g.Body),
			"done-when": "- [ ] " + g.Source + " is no longer reported",
		}}
}

// DeriveReport is what one tick did, task ids sorted.
type DeriveReport struct {
	Filed, Readied, Closed []string
}

// Derive is one tick of an adapter: every gap it reports open is filed (once,
// by whichever fleet gets there first) and made ready unless claimed, done or
// closed; every derived task of this adapter whose gap it no longer reports is
// closed and taken off the ready queue, so it disappears within the tick.
// Only sources beginning "<adapter>:" are this adapter's to file or close.
func (r Repo) Derive(s Signer, adapter string, gaps []Gap, a Auth, now int64) (DeriveReport, error) {
	if err := HoldsKey(a, s); err != nil {
		return DeriveReport{}, err
	}
	var rep DeriveReport
	prefix := adapter + ":"
	st, _, err := NewReader(r, a).Read()
	if err != nil {
		return rep, err
	}
	open := map[string]bool{}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i].Source < gaps[j].Source })
	for _, g := range gaps {
		if !strings.HasPrefix(g.Source, prefix) {
			return rep, fmt.Errorf("derive: %s reported %q, outside %s", adapter, g.Source, prefix)
		}
		id := DerivedID(g.Source)
		open[id] = true
		t := st.Tasks[id]
		if t == nil {
			e := derivedEvent(g)
			if err := CheckBudget(st, e); err != nil {
				return rep, err
			}
			if _, err := r.Append(s, 0, e, now); err != nil {
				return rep, err
			}
			rep.Filed = append(rep.Filed, id)
		} else if t.Closed != nil || t.Done != nil {
			continue
		}
		if r.resolve(ReadyPrefix+id) != "" || r.resolve(ClaimPrefix+id) != "" || r.resolve(DonePrefix+id) != "" {
			continue
		}
		switch err := r.MakeReady(a, s, id, g.Objective, g.Priority, now); {
		case err == nil:
			rep.Readied = append(rep.Readied, id)
		case errors.Is(err, ErrMoved):
			// Another fleet readied or claimed it first: the meeting the
			// shared id exists for.
		default:
			return rep, err
		}
	}
	ids := make([]string, 0, len(st.Tasks))
	for id, t := range st.Tasks {
		if strings.HasPrefix(t.Source, prefix) && !open[id] && t.Closed == nil && t.Done == nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := r.close(s, st.Tasks[id], "gap-closed", "gap closed: "+st.Tasks[id].Source+" is no longer reported", now); err != nil {
			return rep, err
		}
		rep.Closed = append(rep.Closed, id)
	}
	return rep, nil
}

// Expire closes every filed task that set a TTL and has had no lease and no
// activity for it, and takes it off the ready queue. A task filed without a
// TTL never expires: pruning the backlog is a planner's call (Close), made
// from a read of it (view.Backlog), never a timer's. Derived tasks live as
// long as their gap; a claimed task lives as long as its lease.
func (r Repo) Expire(s Signer, a Auth, now int64) ([]string, error) {
	if err := HoldsKey(a, s); err != nil {
		return nil, err
	}
	st, _, err := NewReader(r, a).Read()
	if err != nil {
		return nil, err
	}
	var gone []string
	for id, t := range st.Tasks {
		if t.TTL == 0 || t.Source != "" || t.Closed != nil || t.Done != nil || now-t.LastAt < t.TTL || r.resolve(ClaimPrefix+id) != "" {
			continue
		}
		gone = append(gone, id)
	}
	sort.Strings(gone)
	for _, id := range gone {
		why := fmt.Sprintf("expired: no lease, source or activity for %ds", now-st.Tasks[id].LastAt)
		if err := r.close(s, st.Tasks[id], "expired", why, now); err != nil {
			return nil, err
		}
	}
	return gone, nil
}

// Close cancels a task: a planner or gardener records why, and the task
// leaves the ready queue. It is how backlog refinement ends a task that will
// not be done; the reason stays in the record. The worker that filed a task
// may close it too while nobody holds a lease on it, so a filing made by
// mistake needs no planner.
func (r Repo) Close(s Signer, task, outcome, why string, a Auth, now int64) error {
	if err := HoldsKey(a, s); err != nil {
		return err
	}
	if strings.TrimSpace(why) == "" {
		return fmt.Errorf("close needs a reason")
	}
	st, _, err := NewReader(r, a).Read()
	if err != nil {
		return err
	}
	t := st.Tasks[task]
	switch {
	case t == nil:
		return fmt.Errorf("no task %s", task)
	case t.Closed != nil:
		return fmt.Errorf("%s is already closed: %s", task, t.Closed.Text)
	case t.Done != nil:
		return fmt.Errorf("%s is done", task)
	}
	if !MayWrite(a, s.Agent, KindClose, now) {
		if !FilerMayClose(a, s.Agent, t, now) {
			return fmt.Errorf("%w: %s is not a planner, gardener or personal agent, nor the worker that filed %s", ErrRole, s.Agent, task)
		}
		if oid := r.resolve(ClaimPrefix + task); oid != "" {
			if l, err := r.readLease(oid, a); err != nil || l.Expires > now {
				return fmt.Errorf("%w: %s is claimed; its filer may close it only while nobody holds it", ErrRole, task)
			}
		}
	}
	if err := CheckClose(StatusesOf(a), t, outcome, canFor(a, s.Agent, now)); err != nil {
		return err
	}
	return r.close(s, t, outcome, why, now)
}

// FilerMayClose says agent, a worker, filed t, and so may close it without
// a planner's role. Close also needs it unclaimed; the fold, which sees no
// leases, checks only this.
func FilerMayClose(a Auth, agent string, t *Task, at int64) bool {
	return t != nil && t.FiledBy == agent && a.Can(agent, RoleWorker, at)
}

// close appends a close event on t, then withdraws the task's ready marker
// if it has one. The event is the record; the withdrawal keeps agents from
// claiming what is closed. A withdrawal that loses to a claim leaves the
// claim: the holder will find the task closed when it reads. The close
// names t's latest unclose (AfterUnclose), so it folds after it.
func (r Repo) close(s Signer, t *Task, outcome, why string, now int64) error {
	e := Event{V: 1, Kind: KindClose, Task: t.ID, Outcome: outcome, Text: why}
	AfterUnclose(t, &e)
	if _, err := r.Append(s, 0, e, now); err != nil {
		return err
	}
	return r.Unready(s, t.ID, now)
}

// Unready withdraws the ready marker of a closed task, if it has one. A
// close while someone holds the task leaves the claim, and that holder's
// release or a reap puts a ready marker back; this takes it off again.
// The caller has read that the task is closed.
func (r Repo) Unready(s Signer, task string, now int64) error {
	head := r.headOf(task)
	ready := r.resolve(ReadyPrefix + task)
	if ready == "" {
		return nil
	}
	m, err := r.marker(s, ready, Lease{Task: task, State: "closed"}, now)
	if err != nil {
		return err
	}
	if err := r.transact("delete "+ReadyPrefix+task+" "+ready, moveHead(task, m, head)); err != nil && !errors.Is(err, ErrMoved) {
		if r.LocalOnly() {
			return nil
		}
		return err
	}
	return nil
}
