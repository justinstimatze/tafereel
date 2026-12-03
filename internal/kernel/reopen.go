package kernel

import (
	"errors"
	"fmt"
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
