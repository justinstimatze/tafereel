package kernel

import (
	"errors"
	"fmt"
	"strings"
)

// KindReopen revokes a task's Done after a second check found it short. Its
// text is why and Of the verifier charged with the miss; every verdict
// recorded at or before it stops counting.
const KindReopen = "reopen"

// Reopen is one re-check that revoked a task's Done.
type Reopen struct {
	Entry
	Verifier string `json:"verifier"` // whose verdict it revoked
}

// LastReopen is the latest re-check that revoked t's Done, nil if none.
func (t *Task) LastReopen() *Reopen {
	if len(t.Reopens) == 0 {
		return nil
	}
	return &t.Reopens[len(t.Reopens)-1]
}

// CheckReopen refuses a reopen of a task that is not Done, or by the agent
// whose verdict it would revoke: a re-check only measures the verify step
// when someone else makes it.
func CheckReopen(t *Task, e *Event, agent string) error {
	if t != nil && t.Done != nil && e.Of == "" {
		e.Of = t.Done.By
	}
	switch {
	case t == nil:
		return errors.New("no such task")
	case t.Done == nil:
		return fmt.Errorf("%s is not Done; only a Done task is reopened", t.ID)
	case t.Done.By == agent:
		return fmt.Errorf("%s verified %s itself; a re-check that measures the verify step is someone else's", agent, t.ID)
	case e.Of != t.Done.By:
		return fmt.Errorf("%s was verified by %s, not %s", t.ID, t.Done.By, e.Of)
	}
	return nil
}

// KindUnclose takes back a close: a task closed without Done (canceled,
// obsolete, a duplicate, done elsewhere) is open again. Its text is why, and
// its Base names the close it takes back, so it folds after that close
// whatever the clocks say and never undoes a later one. The fold restores
// the status the task had when it was closed, else the workflow's first
// open status, dated to the unclose, so a tracker mirroring the task moves
// it back. Nobody is charged: a close is a planner's call, not a check that
// missed. It is not a reopen, which revokes a Done and charges its verifier.
const KindUnclose = "unclose"

// Unclose is one close taken back: who took it back, when and why, and
// the close it undid.
type Unclose struct {
	Entry
	Closed   Entry  `json:"closed"`              // the close it took back
	ClosedAs string `json:"closed_as,omitempty"` // that close's outcome
}

// LastUnclose is the latest close taken back on t, nil if none.
func (t *Task) LastUnclose() *Unclose {
	if len(t.Uncloses) == 0 {
		return nil
	}
	return &t.Uncloses[len(t.Uncloses)-1]
}

// AfterUnclose names t's latest unclose as the Base of e, a close or a
// status move written on t, so the fold orders e after that unclose
// whatever the clocks say. Without it a close or move written once the task
// was open again, by a writer whose clock is behind the unclose's (or in
// the same second, losing the tie on oid), would fold before the unclose:
// the close dropped as the task being already closed, the move overwritten
// by the status the unclose restores. Base means nothing else on either
// kind, and an unclose missing from a reader's events orders nothing.
func AfterUnclose(t *Task, e *Event) {
	if t == nil || e.Base != "" || e.Kind != KindClose && e.Kind != KindStatus {
		return
	}
	if u := t.LastUnclose(); u != nil {
		e.Base = u.ID
	}
}

// FilerMayUnclose says agent may take back the close standing on t without
// a planner's role: it filed t as a worker (FilerMayClose) and the close is
// its own. A filer withdraws its own filing and may change its mind; a
// planner's, gardener's or expiry's close is theirs to take back.
func FilerMayUnclose(a Auth, agent string, t *Task, at int64) bool {
	return FilerMayClose(a, agent, t, at) && t.Closed != nil && t.Closed.By == agent
}

// CheckUnclose refuses taking back a close on a task that is not closed, or
// one that names a close other than the one standing; an unclose that
// names none is given the standing close. It fills in the status the task
// goes back to (RestoredStatus), so that is judged once, when written.
func CheckUnclose(defs []StatusDef, t *Task, e *Event) error {
	switch {
	case t == nil:
		return errors.New("no such task")
	case t.Done != nil:
		return fmt.Errorf("%s is Done, not closed; a failed re-check reopens it (reopen)", t.ID)
	case t.Closed == nil:
		return fmt.Errorf("%s is not closed", t.ID)
	case e.Base == "":
		e.Base = t.Closed.ID
	case e.Base != t.Closed.ID:
		return fmt.Errorf("%s's standing close is %s, not %s", t.ID, t.Closed.ID, e.Base)
	}
	if e.Status == "" {
		e.Status = RestoredStatus(defs, t)
	}
	return nil
}

// RestoredStatus is the status a closed task goes back to when its close is
// taken back: the one it had when it was closed, else (it had none, or a
// done or closed name) the workflow's first open status.
func RestoredStatus(defs []StatusDef, t *Task) string {
	if d, ok := FindStatus(defs, t.Status); ok && d.Stage != StageDone && d.Stage != StageClosed {
		return d.Name
	}
	for _, d := range defs {
		if d.Stage == StageOpen {
			return d.Name
		}
	}
	return ""
}

// Unclose takes back the close on a closed task, with why. A planner,
// gardener or personal agent may, and the worker that filed it may take
// back its own close while nobody holds it. The task comes back open and unqueued; a
// planner readies it again.
func (r Repo) Unclose(s Signer, task, why string, a Auth, now int64) (string, error) {
	if err := HoldsKey(a, s); err != nil {
		return "", err
	}
	if strings.TrimSpace(why) == "" {
		return "", fmt.Errorf("reopening a closed task needs a reason")
	}
	st, _, err := NewReader(r, a).Read()
	if err != nil {
		return "", err
	}
	t := st.Tasks[task]
	if t == nil {
		return "", fmt.Errorf("no task %s", task)
	}
	e := Event{V: 1, Kind: KindUnclose, Task: task, Text: why}
	if err := CheckUnclose(StatusesOf(a), t, &e); err != nil {
		return "", err
	}
	if !MayWrite(a, s.Agent, KindUnclose, now) {
		if !FilerMayUnclose(a, s.Agent, t, now) {
			return "", fmt.Errorf("%w: %s is not a planner, gardener or personal agent, nor the worker that filed %s and closed it (closed by %s)", ErrRole, s.Agent, task, t.Closed.By)
		}
		if oid := r.resolve(ClaimPrefix + task); oid != "" {
			if l, err := r.readLease(oid, a); err != nil || l.Expires > now {
				return "", fmt.Errorf("%w: %s is claimed; its filer may reopen it only while nobody holds it", ErrRole, task)
			}
		}
	}
	return r.Append(s, 0, e, now)
}

// unclose folds a KindUnclose into t: the close it names, if still
// standing, is taken back, and t moves to the status the event names (the
// one it had before the close, chosen when written), dated to the unclose
// so a tracker mirroring it moves it back. An unclose naming no status
// restores one as RestoredStatus does under today's workflow.
func unclose(t *Task, e Recorded, defs []StatusDef) string {
	switch {
	case t.Closed == nil:
		return "task is not closed"
	case e.Base != t.Closed.ID:
		return "names a close that is not the standing one"
	}
	t.Uncloses = append(t.Uncloses, Unclose{Entry: Entry{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text}, Closed: *t.Closed, ClosedAs: t.ClosedAs})
	t.Closed, t.ClosedAs = nil, ""
	name := e.Status
	if name == "" {
		name = RestoredStatus(defs, t)
	}
	if name == "" {
		return ""
	}
	d, ok := FindStatus(defs, name)
	if ok {
		name = d.Name
	}
	t.StatusWas, t.Status, t.StatusAt, t.StatusBy = t.Status, name, e.At, e.Agent
	t.Untriaged = ok && d.Stage == StageTriage
	return ""
}
