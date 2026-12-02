package kernel

import (
	"fmt"
	"time"
)

// KindHold stops the work on a task until a person lifts it: Linear's agent
// stop. Only a person's own agent signs one (RolesFor), with the reason. While
// a task is held, its leased writes and renews are refused (gate.fence), and
// claim and next pass it over (MayTake); a release still goes through, so the
// holder can hand back what it has. KindUnhold lifts it, carrying no text.
// The newest of the two in fold order stands.
const (
	KindHold   = "hold"
	KindUnhold = "unhold"
)

// Hold is the hold standing on t, nil when none is: the newest of its holds
// and lifts, if that is a hold.
func Hold(t *Task) *Entry {
	if t == nil || len(t.Holds) == 0 || t.Holds[len(t.Holds)-1].Text == "" {
		return nil
	}
	return &t.Holds[len(t.Holds)-1]
}

// Held says who stopped work on t, when and why, or nil when it is not held.
func Held(t *Task) error {
	h := Hold(t)
	if h == nil {
		return nil
	}
	return fmt.Errorf("%w: %s held %s at %s: %s; a person's own agent lifts it with unhold", ErrHeld, h.By, t.ID, time.Unix(h.At, 0).UTC().Format(time.RFC3339), h.Text)
}
