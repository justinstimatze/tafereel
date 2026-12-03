package gate

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// leased are the writes that change a task's work: what it says, the proof,
// the handoff and where it stands. Comments, questions, answers and fields
// stay free for anyone the role table allows, so a worker can ask about a
// task before taking it and an importer can land a label on a held one.
var leased = map[string]bool{kernel.KindPatch: true, kernel.KindEvidence: true, kernel.KindHandoff: true, kernel.KindStatus: true}

// fence checks a leased write against the task's lease and stamps it with
// the lease's epoch, so a writer that forgot its fence (the CLI never sends
// one) still writes under it. While someone else holds the task, nobody
// else changes its work; with no live lease, a write that only the worker
// role allows needs a claim first (except evidence from the task's last
// holder, even once its own lease ran out), and a write fenced by an ended lease is refused here rather than
// dropped silently by the fold.
func (g Gate) fence(s kernel.Signer, e *kernel.Event) error {
	if !leased[e.Kind] {
		return nil
	}
	if err := g.held(e.Task); err != nil {
		return err
	}
	l, err := g.Repo.LeaseOf(e.Task, g.Auth)
	if err != nil {
		return err
	}
	now := g.at()
	if now == 0 {
		now = time.Now().Unix()
	}
	if l != nil && l.State == "claimed" && l.Expires > now {
		if l.Holder != s.Agent {
			return fmt.Errorf("%w: %s holds %s until %s; its work is theirs while they do", kernel.ErrNotHolder, l.Holder, e.Task, time.Unix(l.Expires, 0).UTC().Format(time.RFC3339))
		}
		if e.Fence != 0 && e.Fence != l.Epoch {
			return fmt.Errorf("%w: this write carries lease epoch %d, and %s is held under epoch %d", kernel.ErrNotClaimed, e.Fence, e.Task, l.Epoch)
		}
		e.Fence = l.Epoch
		return g.heartbeat(s, l, e.Kind, now)
	}
	if l != nil && l.State == "claimed" && l.Holder == s.Agent {
		if e.Kind == kernel.KindEvidence && (e.Fence == 0 || e.Fence == l.Epoch) {
			// Its own lease ran out and nobody reaped it: it is still the
			// last holder, so its proof lands as it would after a release.
			return nil
		}
		return fmt.Errorf("%w: on %s at %s", kernel.ErrLeaseRanOut, e.Task, time.Unix(l.Expires, 0).UTC().Format(time.RFC3339))
	}
	if e.Fence != 0 {
		return fmt.Errorf("%w: the lease this write carries (epoch %d) on %s has ended", kernel.ErrNotClaimed, e.Fence, e.Task)
	}
	if e.Kind == kernel.KindEvidence {
		// Proof often comes after the work: a walk once it merged, a check
		// on the deploy. The last holder may add it without claiming again.
		last, err := g.lastHolder(e.Task)
		if err != nil {
			return err
		}
		if last == s.Agent {
			return nil
		}
	}
	if g.Auth != nil && !slices.ContainsFunc(kernel.RolesFor[e.Kind], func(r string) bool { return r != kernel.RoleWorker && g.Auth.Can(s.Agent, r, now) }) {
		return fmt.Errorf("%w: a worker writes %s on %s only under its lease", kernel.ErrNotClaimed, e.Kind, e.Task)
	}
	return nil
}

// heartbeat extends the holder's live lease l by its own length when less
// than half of it is left, so an agent that keeps working on its task keeps
// it without a renew call, and one that stops lets it lapse. The renew is
// conditioned on l, so a reap that landed first still wins. A handoff never
// beats: it comes with a release, which moves the lease itself. A host that
// refuses the renew does not refuse the write; a lost lease does.
func (g Gate) heartbeat(s kernel.Signer, l *kernel.Lease, kind string, now int64) error {
	ttl := l.Expires - l.At
	if kind == kernel.KindHandoff || ttl <= 0 || l.Expires-now >= ttl/2 {
		return nil
	}
	if _, err := g.Renew(s, l.Task, ttl, now); errors.Is(err, kernel.ErrLost) || errors.Is(err, kernel.ErrNotHolder) {
		return err
	}
	return nil
}

// lastHolder is who held t's most recent lease, "" if none ever did.
func (g Gate) lastHolder(task string) (string, error) {
	h, err := g.Repo.History(task, g.Auth)
	if err != nil {
		return "", err
	}
	top := 0
	for ep := range h {
		top = max(top, ep)
	}
	return h[top].Holder, nil
}
