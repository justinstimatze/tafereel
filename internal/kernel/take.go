package kernel

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// Who may take a task is a rule about the task, checked on every claim
// however the agent found it. The delegate alone may take a delegated task,
// until it waits to be checked: then the delegate is its builder, and the
// delegation no longer keeps the check from anyone else.
// An assignee, person or agent, keeps it for itself and the person's
// agents. Anyone may take an unassigned task. Which task an agent takes is its
// own choice: it searches with its own criteria and claims by id, or asks
// ClaimNext, which offers what is its own first.

// HandsOffLabel marks a task people-only, as linear-strict's label of the
// same name does: no agent may claim it, whoever it is held for.
const HandsOffLabel = "no-agents"

// MayTake says why agent may not claim t, or nil. A task the state lacks
// has no assignee, so anyone may take it.
func MayTake(t *Task, agent string) error {
	if t == nil {
		return nil
	}
	if err := Held(t); err != nil {
		return err
	}
	if t.Untriaged {
		return fmt.Errorf("%w: %s is in %s, not yet sorted", ErrUntriaged, t.ID, t.Status)
	}
	if slices.Contains(t.Lists["labels"], HandsOffLabel) {
		return fmt.Errorf("%s is labelled %s: people only", t.ID, HandsOffLabel)
	}
	if d := t.Fields["delegate"]; d != "" && !checking(t) {
		if d != agent {
			return fmt.Errorf("%s is delegated to %s", t.ID, d)
		}
		return nil
	}
	if a := t.Fields["assignee"]; a != "" && a != agent && a != Principal(agent) {
		return fmt.Errorf("%s is assigned to %s", t.ID, a)
	}
	return nil
}

// Pick is what an agent asks ClaimNext for. Empty takes anything it may.
type Pick struct {
	Objective string   // only tasks under this objective
	Labels    []string // only tasks carrying every one of these labels
	Mine      bool     // only tasks delegated to the agent or assigned to it or its person
	// Unpromoted holds the checks whose cited commits main lacks
	// (WaitingOnMain): no verifier can pass them until a promotion, so next
	// passes over them.
	Unpromoted map[string]bool
}

// tier orders what an agent may take: delegated to it, then assigned to it
// or its person, then the rest. A task delegated to another agent is in the
// rest whoever its assignee is: the agent may take it only as a check of the
// delegate's work, which is not its own (Pick.Mine).
func tier(t *Task, agent string) int {
	switch {
	case t == nil:
		return 2
	case t.Fields["delegate"] == agent:
		return 0
	case t.Fields["delegate"] != "":
		return 2
	case t.Fields["assignee"] != "":
		return 1
	}
	return 2
}

// rankIn is where objective id stands in the order a person ranked
// objectives in (State.Focus): its rank, and every unranked objective (or
// none) after every ranked one.
func rankIn(focus map[string]int, id string) int {
	if r, ok := focus[id]; ok {
		return r
	}
	return math.MaxInt
}

// InScope reports whether agent's delegation reaches task t, queued under
// objective (for a task this reader has not folded): an agent limited to
// some objectives (grant -objectives) takes no task under any other.
func InScope(keys Auth, agent string, t *Task, objective string) bool {
	if t == nil {
		t = &Task{Objective: objective}
	}
	return OutOfScope(keys, agent, t, Event{}) == ""
}

// othersWork says next leaves t to another fleet: it sits under an objective
// another person owns (State.Owners), and is neither delegated nor assigned
// to agent or its person. A claim by name still takes it.
func othersWork(st *State, t *Task, objective, agent string) bool {
	if st == nil {
		return false
	}
	if t != nil {
		objective = t.Objective
	}
	owner := st.Owners[objective]
	return owner != "" && owner != PersonOf(agent) && tier(t, agent) == 2
}

func (p Pick) wants(t *Task, l Lease, agent string) bool {
	if p.Objective != "" && l.Objective != p.Objective {
		return false
	}
	if p.Mine && tier(t, agent) == 2 {
		return false
	}
	for _, want := range p.Labels {
		if t == nil || !slices.Contains(t.Lists["labels"], want) {
			return false
		}
	}
	return true
}

// ClaimNext takes the best ready task agent may take that p wants: its own
// first (delegated, then assigned), then by its objective's rank (focus),
// then by priority, oldest, lowest id. It passes over an objective's tasks
// while the objective has as many claimed as its WIP limit, except work
// delegated to agent. It
// passes over a task agent itself released until someone else writes to it
// (changedSince); one it worked on in that lease comes back after
// ReleasedRest. A task released for a person's answer or access
// (waitsOnPerson) is passed over for every agent until someone other than
// the agent that released it writes to it. It
// tries them in that order until one claim wins, which is Linda's in():
// take a matching tuple, atomically. st is the folded state the task's
// assignee, delegate and labels are read from. When none wins, the error
// wraps ErrNotReady and counts what was left out and why.
func (r Repo) ClaimNext(s Signer, st *State, p Pick, ttl, now int64, keys Auth) (Lease, error) {
	if err := HoldsKey(keys, s); err != nil {
		return Lease{}, err
	}
	ready, err := r.List(ReadyPrefix, keys)
	if err != nil {
		return Lease{}, err
	}
	task := func(id string) *Task {
		if st == nil {
			return nil
		}
		return st.Tasks[id]
	}
	// A task whose verdict stopped counting is off every queue: its verify
	// deleted the ready ref. A verifier who never held it is offered it
	// first, as a verify and not a lease: the verify updates the stale
	// verdict, and of two racing verifiers one wins.
	offers, err := r.VerifyOffers(s.Agent, st, keys, now)
	if err != nil {
		return Lease{}, err
	}
	for _, id := range offers {
		if t := task(id); MayTake(t, s.Agent) == nil && !othersWork(st, t, "", s.Agent) && InScope(keys, s.Agent, t, "") && p.wants(t, Lease{Objective: t.Objective}, s.Agent) {
			return Lease{Task: id, Objective: t.Objective, State: StateToVerify, At: now}, nil
		}
	}
	// An objective at its WIP limit has that many of its tasks claimed and
	// unexpired; next leaves the rest of its tasks for later.
	full := map[string]bool{}
	if st != nil && len(st.WIP) > 0 {
		claims, err := r.List(ClaimPrefix, keys)
		if err != nil {
			return Lease{}, err
		}
		n := map[string]int{}
		for _, c := range claims {
			if c.Expires > now {
				obj := c.Objective
				if t := task(c.Task); t != nil {
					obj = t.Objective
				}
				n[obj]++
			}
		}
		for obj, limit := range st.WIP {
			full[obj] = n[obj] >= limit
		}
	}
	var cands []Lease
	held, outside, waiting, unchecked, atLimit := 0, 0, 0, 0, 0
	today := time.Unix(now, 0).UTC().Format("2006-01-02")
	blocked := blockedTasks(st)
	untriaged := 0
	for _, l := range ready {
		t := task(l.Task)
		switch {
		case t != nil && t.Closed != nil:
			// Closed while held, then handed back: not work. Take its
			// marker off the queue so nobody else meets it.
			_ = r.Unready(s, l.Task, now)
		case t != nil && t.Untriaged:
			untriaged++ // waits to be sorted: a planner or person moves it out of triage
		case MayTake(t, s.Agent) != nil, othersWork(st, t, l.Objective, s.Agent):
			held++ // another fleet's: claim it by name to help
		case !p.wants(t, l, s.Agent), !InScope(keys, s.Agent, t, l.Objective):
			outside++
		case t != nil && t.Fields["start"] > today, blocked[l.Task], p.Unpromoted[l.Task]:
			waiting++ // claim it by name to start anyway
		case checking(t) && !keys.Can(s.Agent, RoleVerifier, now):
			unchecked++ // a check, not new work: next keeps it for a verifier
		case full[l.Objective] && tier(t, s.Agent) != 0:
			atLimit++ // claim it by name to start anyway
		default:
			cands = append(cands, l)
		}
	}
	var focus map[string]int
	if st != nil {
		focus = st.Focus
	}
	sort.Slice(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if ta, tb := tier(task(a.Task), s.Agent), tier(task(b.Task), s.Agent); ta != tb {
			return ta < tb
		}
		if ra, rb := rankIn(focus, a.Objective), rankIn(focus, b.Objective); ra != rb {
			return ra < rb
		}
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		if a.At != b.At {
			return a.At < b.At
		}
		return a.Task < b.Task
	})
	built, released, onPerson, unverifiable := 0, 0, 0, 0
	for _, c := range cands {
		if t := task(c.Task); checking(t) {
			if t.Fields["delegate"] == s.Agent {
				built++
				continue
			}
			h, err := r.History(c.Task, keys)
			if err != nil {
				return Lease{}, err
			}
			if slices.ContainsFunc(slices.Collect(maps.Values(h)), func(t Tenure) bool { return t.Holder == s.Agent }) {
				built++ // claim it by name to check your own work anyway
				continue
			}
			// Where verification must be independent, a lease would make
			// the verifier a holder its own verify refuses. It is offered
			// as a verify, with no lease, once verify would take it, and
			// passed over until then.
			if Independent(keys) {
				if wroteUnderLease(t, s.Agent) != "" {
					built++
					continue
				}
				if len(taskRefusals(t, s.Agent, now, keys)) > 0 {
					unverifiable++
					continue
				}
				return Lease{Task: c.Task, Objective: t.Objective, State: StateToVerify, At: now}, nil
			}
		}
		if t := task(c.Task); c.EndedBy == "release" && (waitsOnPerson(t) || !changedSince(t, c.At, s.Agent)) {
			h, err := r.History(c.Task, keys)
			if err != nil {
				return Lease{}, err
			}
			ten := h[c.Epoch]
			if waitsOnPerson(t) && !waitEnded(t, c.At, ten.Holder) {
				onPerson++ // every agent would meet the same wall until a person answers
				continue
			}
			if ten.Holder == s.Agent && !changedSince(t, c.At, s.Agent) && (now-c.At < ReleasedRest || !workedIn(t, s.Agent, ten.Start, ten.End)) {
				released++ // claim it by name to take it back
				continue
			}
		}
		l, err := r.Claim(s, c.Task, ttl, now, keys)
		if err == nil {
			return l, nil
		}
		if !errors.Is(err, ErrNotReady) {
			return Lease{}, err
		}
	}
	if held+untriaged+outside+waiting+built+unchecked+unverifiable+released+onPerson+atLimit == 0 {
		return Lease{}, ErrNotReady
	}
	return Lease{}, fmt.Errorf("%w: of %d ready, %d are for someone else, %d wait to be sorted out of triage, %d are outside what you asked for, %d wait for a start date, a blocker or a promotion to main, %d wait for a verifier to check them, %d wait for someone other than you to check work you held, %d wait to be checked but verify would refuse them yet, %d you released and nobody else has written to since, %d were given back for a person's answer nobody has given yet and %d wait while their objective has as many claimed as its wip limit", ErrNotReady, len(ready), held, untriaged, outside, waiting, unchecked, built, unverifiable, released, onPerson, atLimit)
}

// ReleasedRest is how long next passes over a task its agent released after
// working on it: long enough to cover one loop with a narrower focus than
// the queue (a night of a person's priorities), short enough that work
// released half done comes back to an agent that alone may take it. A task
// released untouched was declined, and stays passed over until someone
// else writes to it.
const ReleasedRest = 12 * 3600

// workedIn says agent left evidence or a section version on t between
// start and end: the lease it released held work, not only a look.
func workedIn(t *Task, agent string, start, end int64) bool {
	if t == nil {
		return false
	}
	in := func(by string, at int64) bool { return by == agent && at >= start && at <= end }
	for _, e := range t.Evidence {
		if in(e.By, e.At) {
			return true
		}
	}
	for _, sec := range t.Sections {
		if in(sec.Current.By, sec.Current.At) {
			return true
		}
		for _, v := range sec.History {
			if in(v.By, v.At) {
				return true
			}
		}
	}
	return false
}

// changedSince says someone other than agent added to t after at: a
// comment, a question or answer, evidence, a handoff or a section edit.
// That is what brings a task agent released back into what next offers
// it. Until then the release was the agent's own call on it, and next
// offering it again makes a loop with a narrower focus than the queue pick
// around it each time. Bookkeeping does not count: a field change or the
// import's source section, which a tracker's echo of the release itself
// rewrites minutes after it.
func changedSince(t *Task, at int64, agent string) bool {
	if t == nil {
		return false
	}
	other := func(by string, when int64) bool { return when > at && by != agent }
	for _, c := range t.Comments {
		if other(c.By, c.At) {
			return true
		}
	}
	for _, q := range t.Questions {
		if other(q.By, q.At) || q.Answer != nil && other(q.Answer.By, q.Answer.At) {
			return true
		}
	}
	for _, es := range [][]Entry{t.Evidence, t.Handoffs} {
		for _, e := range es {
			if other(e.By, e.At) {
				return true
			}
		}
	}
	for name, sec := range t.Sections {
		if name == "source" {
			continue
		}
		for _, v := range append(slices.Clone(sec.History), sec.Current) {
			if other(v.By, v.At) {
				return true
			}
		}
	}
	return false
}

// waitsOnPerson says t's last handoff gave it back for a person's answer,
// action or access, or for a review: no rest brings it back to the agent
// that released it, only someone else adding to it.
func waitsOnPerson(t *Task) bool {
	if t == nil || len(t.Handoffs) == 0 {
		return false
	}
	r := t.Handoffs[len(t.Handoffs)-1].Reason
	return r == "needs-person" || r == "needs-access" || r == "needs-review"
}

// WaitingOn says why t is not to be taken, by name or by next: its last
// handoff gave it back to wait on someone (waitsOnPerson), and nobody but
// the agent that released it has added to it since, so any agent would
// meet the same wall. "" when it may be taken.
func WaitingOn(t *Task) string {
	if !waitsOnPerson(t) {
		return ""
	}
	h := t.Handoffs[len(t.Handoffs)-1]
	if waitEnded(t, h.At, h.By) {
		return ""
	}
	also := ""
	if h.Reason == "needs-review" {
		also = ", or when " + h.By + " adds evidence citing the merge as commit:<sha>"
	}
	return fmt.Sprintf("%s gave it back %s (%s), and nobody else has added to it since; it comes back when someone answers, comments, adds evidence or edits a section%s",
		h.By, time.Unix(h.At, 0).UTC().Format("2006-01-02 15:04 UTC"), h.Reason, also)
}

// waitEnded says the wait t was given back for, at at by releaser, is
// over: someone else has added to it since, or, for a review, the
// releaser added evidence citing a commit after the release. A merge is
// something the releaser sees and can cite; an answer or access is not,
// and neither is a review: a run or its own account proves no one looked,
// so only someone else's comment or verify ends that.
func waitEnded(t *Task, at int64, releaser string) bool {
	if changedSince(t, at, releaser) {
		return true
	}
	if r := t.Handoffs[len(t.Handoffs)-1].Reason; r != "needs-review" {
		return false
	}
	return slices.ContainsFunc(t.Evidence, func(e Entry) bool {
		return e.By == releaser && e.At > at && strings.HasPrefix(e.Ref, "commit:")
	})
}

// blockedTasks is every unfinished task an unfinished task blocks: one
// named in its own blocked-by, or named in the blocker's blocks, which is
// the side the Linear import fills. A blocker the state lacks blocks
// nothing.
func blockedTasks(st *State) map[string]bool {
	out := map[string]bool{}
	if st == nil {
		return out
	}
	find := func(ref string) (string, *Task) {
		if t := st.Tasks[ref]; t != nil {
			return ref, t
		}
		id := st.Keys[ref]
		return id, st.Tasks[id]
	}
	for id, t := range st.Tasks {
		if t.IsFinished() {
			continue
		}
		for _, b := range t.Lists["blocked-by"] {
			if _, u := find(b); u != nil && !u.IsFinished() {
				out[id] = true
			}
		}
		for _, x := range t.Lists["blocks"] {
			if xid, u := find(x); u != nil {
				out[xid] = true
			}
		}
	}
	return out
}

// checking says t waits to be checked: its status is In Review (its work
// waits on a merge), Merged or Verify, or every line of its done-when is
// ticked with a citation, so nothing is left to build. Next offers that
// only to an agent holding the verifier role, and never to one that held
// the task or is its delegate, as a check by its builder measures nothing,
// whether or not the policy requires it.
func checking(t *Task) bool { return Checking(t) }

// Checking is checking for callers outside the kernel.
func Checking(t *Task) bool {
	if t == nil {
		return false
	}
	for _, s := range []string{"In Review", "Merged", "Verify"} {
		if strings.EqualFold(t.Status, s) {
			return true
		}
	}
	dw := t.Sections["done-when"]
	return dw != nil && len(DoneWhenProblems(dw.Current.Text)) == 0
}

// StateToVerify is what ClaimNext returns for a task offered as a verify:
// no lease was taken, and the agent checks it with verify.
const StateToVerify = "to-verify"

// VerifyOffers is every task agent may verify that no queue names: one with
// a recorded verdict that stopped counting (a policy that turned on
// independent verification, a role taken away, a reopen), its done-when
// still fully ticked and cited, no reopen waiting on evidence of its fix,
// neither ready nor held, and never held by
// agent nor delegated to it, as a check by its builder measures nothing.
// Only an agent holding the verifier role is offered any. Oldest first by
// the task's last write, then by id.
func (r Repo) VerifyOffers(agent string, st *State, keys Auth, now int64) ([]string, error) {
	if st == nil || keys == nil || !keys.Can(agent, RoleVerifier, now) {
		return nil, nil
	}
	var cands []*Task
	for _, t := range st.Tasks {
		if offerable(t, agent, now, keys) {
			cands = append(cands, t)
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].LastAt != cands[j].LastAt {
			return cands[i].LastAt < cands[j].LastAt
		}
		return cands[i].ID < cands[j].ID
	})
	var out []string
	for _, t := range cands {
		if r.resolve(ReadyPrefix+t.ID) != "" || r.resolve(ClaimPrefix+t.ID) != "" {
			continue // next or its holder already has it
		}
		h, err := r.History(t.ID, keys)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(slices.Collect(maps.Values(h)), func(ten Tenure) bool { return ten.Holder == agent }) {
			out = append(out, t.ID)
		}
	}
	return out, nil
}

// offerable is what VerifyOffers reads from the fold alone: a verdict that
// stopped counting, not closed, not delegated to agent, no reopen waiting on
// evidence of its fix, and none of the reasons verify refuses on the task
// itself (taskRefusals): what next offers, verify accepts.
func offerable(t *Task, agent string, now int64, auth Auth) bool {
	if t.NotDone == "" || t.Done != nil || t.Closed != nil || t.Fields["delegate"] == agent || awaitingFix(t) {
		return false
	}
	return len(taskRefusals(t, agent, now, auth)) == 0
}

// awaitingFix says t was reopened and nobody has recorded evidence since:
// verify refuses it until someone does, so it is work, not a check.
func awaitingFix(t *Task) bool {
	ro := t.LastReopen()
	if ro == nil {
		return false
	}
	for _, e := range t.Evidence {
		if e.At > ro.At {
			return false
		}
	}
	return true
}
