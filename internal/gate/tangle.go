package gate

import (
	"errors"
	"fmt"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// ProbeTangles fills each tangle's Conflict: the files the two tasks'
// newest cited commits conflict in, by a merge-tree in the code checkout.
// Run only on tangles a pulse raises, which are rare, so a quiet pulse
// never runs git. With no checkout or no commit on either side the probe
// is unavailable and the tangle stands on its scopes alone.
func (g Gate) ProbeTangles(ts []kernel.Tangle) {
	if len(ts) == 0 || g.CodeRoot == "" {
		return
	}
	st, err := g.Read()
	if err != nil {
		return
	}
	for i, t := range ts {
		a, b := st.Tasks[t.A.Task], st.Tasks[t.B.Task]
		if a == nil || b == nil {
			continue
		}
		ts[i].Conflict, _ = kernel.MergeConflict(g.CodeRoot, kernel.NewestCommit(a), kernel.NewestCommit(b))
	}
}

// NoteTangles leaves, for each tangle a pulse raised, one comment on each
// side's task naming the other task, its holder and the shared scopes, so
// the two fleets have a place to settle it that outlives either lease. A
// task already carrying a note naming the other task gets none. It writes
// only when a pulse raised a tangle, so a pulse stays a read otherwise.
func (g Gate) NoteTangles(s kernel.Signer, ts []kernel.Tangle) error {
	if len(ts) == 0 {
		return nil
	}
	st, err := g.Read()
	if err != nil {
		return err
	}
	var errs []error
	for _, t := range ts {
		for _, side := range [][2]kernel.Lease{{t.A, t.B}, {t.B, t.A}} {
			on, other := side[0], side[1]
			task := st.Tasks[on.Task]
			if task == nil {
				continue
			}
			if _, noted := view.TangledWith(task)[other.Task]; noted {
				continue
			}
			text := fmt.Sprintf("%s%s (%s): both declared %s.%s Reply on either task; each one's brief shows the other's comments since this note.",
				view.TanglePrefix, other.Task, other.Holder, strings.Join(t.Scopes, ", "), view.ConflictNote(t.Conflict))
			if _, err := g.Append(s, kernel.Event{Kind: kernel.KindComment, Task: on.Task, Text: text}); err != nil {
				errs = append(errs, fmt.Errorf("noting the tangle on %s: %w", on.Task, err))
			}
		}
	}
	return errors.Join(errs...)
}
