package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
)

// Version is one value a section has held. Nothing is overwritten: a new
// version names the one it supersedes, and old versions stay in History.
type Version struct {
	ID         string `json:"id"` // the event that wrote it
	By         string `json:"by"`
	At         int64  `json:"at"`
	Text       string `json:"text"`
	Supersedes string `json:"supersedes,omitempty"`
}

// Section is a named part of a task: its current version and what came before.
type Section struct {
	Current Version   `json:"current"`
	History []Version `json:"history,omitempty"` // superseded, oldest first
}

// Contest is a patch built on a version that was no longer current. Both
// sides stay until a resolve event names the one that stands.
type Contest struct {
	Section  string  `json:"section"`
	Current  string  `json:"current"` // id of the version current when it arrived
	Proposed Version `json:"proposed"`
	Base     string  `json:"base"`           // the stale version the proposer read
	Task     string  `json:"task,omitempty"` // set only where a contest is listed apart from its task
}

// Entry is an appended note: evidence or a handoff.
type Entry struct {
	ID   string `json:"id"`
	By   string `json:"by"`
	At   int64  `json:"at"`
	Text string `json:"text"`
	Ref  string `json:"ref,omitempty"` // evidence: what it points at outside the text
	// Reason is a handoff's stall reason (Event.Reason), if it gave one.
	Reason string `json:"reason,omitempty"`
	// Spent is evidence's reported cost (Event.Spent).
	Spent *Cost `json:"spent,omitempty"`
}

// Task is a task's folded state.
type Task struct {
	ID        string              `json:"id"`
	Key       string              `json:"key,omitempty"` // short name, e.g. ACME-4132
	Objective string              `json:"objective,omitempty"`
	FiledBy   string              `json:"filed_by"`
	FiledAt   int64               `json:"filed_at,omitempty"`
	Sections  map[string]*Section `json:"sections"`
	Contested []Contest           `json:"contested,omitempty"`
	Evidence  []Entry             `json:"evidence,omitempty"`
	Handoffs  []Entry             `json:"handoffs,omitempty"`
	Rejected  []Version           `json:"rejected,omitempty"` // proposals a resolve turned down
	Source    string              `json:"source,omitempty"`   // derived from this gap
	TTL       int64               `json:"ttl,omitempty"`
	LastAt    int64               `json:"last_at,omitempty"`    // newest event's time: what TTL counts from
	LastBy    string              `json:"last_by,omitempty"`    // who wrote it
	Status    string              `json:"status,omitempty"`     // the last named status set, as the workflow spells it
	StatusAt  int64               `json:"status_at,omitempty"`  // when it was set
	StatusBy  string              `json:"status_by,omitempty"`  // who set it
	StatusWas string              `json:"status_was,omitempty"` // the status before it, so a release can undo a claim's move
	// Untriaged is a task whose status is in the triage stage: filed, not
	// yet sorted. It is not readied, claimed or offered by next.
	Untriaged bool       `json:"untriaged,omitempty"`
	Questions []Question `json:"questions,omitempty"` // asks, numbered in fold order, with their answers
	Comments  []Comment  `json:"comments,omitempty"`  // plain discussion, in fold order
	// Redactions say whose text was deleted from which of this task's
	// events, by whom and when; the text itself reads as RedactedText.
	Redactions []Redaction       `json:"redactions,omitempty"`
	Fields     map[string]string `json:"fields,omitempty"` // scalar fields: assignee, priority, ...
	// Assigned is who last set or cleared the assignee field, and when: a
	// push mirrors an assignee only its own agent set.
	Assigned *Entry              `json:"assigned,omitempty"`
	Lists    map[string][]string `json:"lists,omitempty"`     // list fields, each sorted: labels, links, ...
	Closed   *Entry              `json:"closed,omitempty"`    // ended without Done, and why
	ClosedAs string              `json:"closed_as,omitempty"` // the close's outcome
	Holds    []Entry             `json:"holds,omitempty"`     // persons' holds and lifts in fold order; a lift has no text (Hold)
	Done     *Verdict            `json:"done,omitempty"`
	// ClaimsRewritten is the done-when patch by an agent that has held the
	// task, under a lease or after one, that last changed its claims rather
	// than only ticking them: a worker changed what it will be judged by.
	// A later rewrite by an agent that never held the task clears it.
	ClaimsRewritten *Entry `json:"claims_rewritten,omitempty"`
	// AgreedClaims is the done-when's claims as they stood before the
	// first such rewrite, and AgreedSpec the spec before the first edit by
	// an agent that has held the task: what was asked, before whoever did
	// the work reworded it. An edit by an agent that never held the task
	// resets each. DroppedClaims compares against AgreedClaims.
	AgreedClaims string    `json:"agreed_claims,omitempty"`
	AgreedSpec   *Version  `json:"agreed_spec,omitempty"`
	NotDone      string    `json:"not_done,omitempty"` // why a recorded verdict does not count
	Reopens      []Reopen  `json:"reopens,omitempty"`  // re-checks that revoked Done, oldest first
	Uncloses     []Unclose `json:"uncloses,omitempty"` // closes taken back, oldest first
	// Fenced are this task's events the fold dropped for their lease epoch,
	// in fold order; Text is the event's kind (and section) and the reason.
	Fenced []Entry `json:"fenced,omitempty"`
	// Held are this task's events the last read held back for being dated
	// ahead of the reader's clock (readRange): not folded yet, and named so
	// a fast clock never hides work silently. The reader sets it, not the
	// fold.
	Held []Entry `json:"held,omitempty"`
	// Partial says this is a finished task held Slim: read it whole from
	// its events before showing more than its title, state and fields.
	Partial bool `json:"partial,omitempty"`
}

// Verdict is a verifier's pass that the fold accepted.
type Verdict struct {
	ID      string `json:"id"`
	By      string `json:"by"`
	At      int64  `json:"at"`
	Checked string `json:"checked"` // the Done-when version it checked
}

// Orphan is an event the fold could not place, and why.
type Orphan struct {
	ID, Task, Reason string
}

// State is the fold of every event: tasks by id, plus what could not be placed.
type State struct {
	Tasks     map[string]*Task  `json:"tasks"`
	Keys      map[string]string `json:"keys,omitempty"` // short name to task id
	Orphans   []Orphan          `json:"orphans,omitempty"`
	Spend     map[string]Spend  `json:"spend,omitempty"`     // per objective with a budget
	Decisions []Decision        `json:"decisions,omitempty"` // for people, sorted by objective
	// Focus is each ranked objective's rank (Objective.Rank), which next
	// orders by; an objective absent is unranked.
	Focus map[string]int `json:"focus,omitempty"`
	// WIP is each limited objective's Objective.WIP, which next holds its
	// claims to; an objective absent has no limit.
	WIP map[string]int `json:"wip,omitempty"`
	// Owners is the owner (Objective.Owner) of each objective not open to
	// other fleets: next offers its unassigned tasks only to its owner's
	// agents.
	Owners map[string]string `json:"owners,omitempty"`
	// Activity is every accepted event's agent, kind, task and time, in the
	// fold's causal order: what a person reads to see who is coordinating
	// what. It is derived from the events, so it stays out of the hash.
	Activity []Act `json:"-"`
	// Tip is the hash of the ref tips this state was folded from, set by
	// the reader, so a view can say exactly which workspace state it shows.
	Tip string `json:"-"`
	// OpenOnly says Tasks leaves out every Done or closed task: a reader
	// asked for open work only (Reader.OpenOnly) and loaded it from the
	// snapshot. Finished then counts what was left out.
	OpenOnly bool      `json:"-"`
	Finished *Finished `json:"-"`
}

// Finished counts the Done and closed tasks a state leaves out, in all and
// per objective, so totals read from an open-only state stay whole.
type Finished struct {
	Done   int               `json:"done"`
	Closed int               `json:"closed"`
	ByObj  map[string][2]int `json:"by_objective,omitempty"` // finished, Done
}

// IsFinished says whether a task is Done or closed.
func (t *Task) IsFinished() bool { return t.Done != nil || t.Closed != nil }

// Act is one accepted event, reduced to who did what to which task, when.
type Act struct {
	Agent, Kind, Task string
	At                int64
}

// Fold turns events into state. It is deterministic in the set of events:
// whatever order they arrive in, the same events produce the same bytes.
func Fold(in []Recorded) *State { return FoldFenced(in, nil) }

// FoldFenced is Fold with lease history. An event that carries a fence
// (the lease epoch its writer held) counts only if that epoch's holder wrote
// it before the epoch ended; a holder whose lease was reaped can keep writing
// to its lane, and none of it lands. Events without a fence are not checked
// here; which kinds of event must carry one is policy.
func FoldFenced(in []Recorded, fences map[string]map[int]Tenure) *State {
	return FoldWith(in, Opts{Fences: fences})
}

// Opts carries what the fold checks events against beyond their signatures.
type Opts struct {
	Fences map[string]map[int]Tenure // lease history per task
	// Markers are the lease markers the history was read without
	// (checkChain), shown as orphans of their tasks.
	Markers []Orphan
	Auth    Auth    // roles, judged against the current policy; nil allows all
	Done    []Lease // verifier verdicts from refs/tafereel/done/
	// Objectives, by id, whose budgets the fold enforces: once an
	// objective's tasks carry Budget debiting events, later ones (in the
	// fold's causal order) are orphaned and a decision is raised.
	Objectives map[string]Objective
	// Place is where a lane commit sits, its lane and its place in it, for
	// the cutoffs a lease end or a retirement names; nil judges by date only.
	Place func(oid string) (lanes []string, seq int, ok bool)
}

// FoldWith is the full fold: fencing, role checks against the current
// policy, and Done as only an independent verifier can set it.
func FoldWith(in []Recorded, o Opts) *State {
	st := &State{Tasks: map[string]*Task{}, Keys: map[string]string{}, Spend: map[string]Spend{}, Activity: make([]Act, 0, len(in))}
	for id, ob := range o.Objectives {
		if ob.Budget > 0 {
			st.Spend[id] = Spend{Budget: ob.Budget}
		}
		if ob.Rank > 0 {
			if st.Focus == nil {
				st.Focus = map[string]int{}
			}
			st.Focus[id] = ob.Rank
		}
		if ob.WIP > 0 {
			if st.WIP == nil {
				st.WIP = map[string]int{}
			}
			st.WIP[id] = ob.WIP
		}
		if ob.Owner != "" && !ob.Open {
			if st.Owners == nil {
				st.Owners = map[string]string{}
			}
			st.Owners[id] = ob.Owner
		}
	}
	foldInto(st, in, o)
	applyDone(st, o, nil)
	ids := make([]string, 0, len(st.Spend))
	for id := range st.Spend {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if sp := st.Spend[id]; sp.Budget > 0 && sp.Spent >= sp.Budget {
			why := fmt.Sprintf("objective %s has spent its budget, %d of %d", id, sp.Spent, sp.Budget)
			if sp.Over > 0 {
				why += fmt.Sprintf("; %d write(s) refused", sp.Over)
			}
			st.Decisions = append(st.Decisions, Decision{Objective: id, Owner: o.Objectives[id].Owner, Kind: "budget", Why: why + ": raise it or close the objective"})
		}
	}
	if len(st.Spend) == 0 {
		st.Spend = nil
	}
	return st
}

// foldInto folds events into st: the loop FoldWith and Refold share. The
// orphans end grouped by task, each task's in fold order, so a task folded
// again apart from the rest lists its orphans where a full fold would.
func foldInto(st *State, in []Recorded, o Opts) {
	fences := o.Fences
	evs := causalOrder(once(in))
	taskOf := make(map[string]string, len(evs))
	for _, e := range evs {
		taskOf[e.ID] = e.Task
	}
	orphan := func(e Recorded, why string) {
		st.Orphans = append(st.Orphans, Orphan{ID: e.ID, Task: e.Task, Reason: why})
	}
	redacted := redactedEvents(evs, taskOf, o.Auth)
	var fencedOut []Recorded // each with its reason in Text
	for _, e := range evs {
		if redacted[e.ID] {
			e.Event = e.Event.redacted()
		}
		if e.Fence != 0 {
			if why := fenced(e, fences, o.Place); why != "" {
				orphan(e, why)
				what := e.Kind
				if e.Section != "" {
					what += " " + e.Section
				}
				e.Text = what + ": " + why
				fencedOut = append(fencedOut, e)
				continue
			}
		}
		if p, ok := o.Auth.(*Policy); ok {
			if d := p.Doc.Agents[e.Agent]; d.RetiredAt != 0 && d.RetiredUpto != nil && !upTo(e, d.RetiredUpto, o.Place) {
				orphan(e, fmt.Sprintf("written after %s was retired", e.Agent))
				continue
			}
		}
		if o.Auth != nil && !canAny(o.Auth, e.Agent, RolesFor[e.Kind], e.At) &&
			!(e.Kind == KindClose && FilerMayClose(o.Auth, e.Agent, st.Tasks[e.Task], e.At)) &&
			!(e.Kind == KindUnclose && FilerMayUnclose(o.Auth, e.Agent, st.Tasks[e.Task], e.At)) {
			orphan(e, fmt.Sprintf("not authorized: %s holds none of %v for %s", e.Agent, RolesFor[e.Kind], e.Kind))
			continue
		}
		t := st.Tasks[e.Task]
		if e.Kind != KindFile && t == nil {
			orphan(e, "task not filed (yet)")
			continue
		}
		if o.Auth != nil {
			if why := OutOfScope(o.Auth, e.Agent, t, e.Event); why != "" {
				orphan(e, why)
				continue
			}
		}
		if Debits(e.Kind) && !(e.Kind == KindFile && t != nil) {
			obj := e.Objective
			if t != nil {
				obj = t.Objective
			}
			if ob, ok := o.Objectives[obj]; ok && ob.Budget > 0 {
				sp := st.Spend[obj]
				sp.Budget = ob.Budget
				if sp.Spent >= ob.Budget {
					sp.Over++
					st.Spend[obj] = sp
					orphan(e, fmt.Sprintf("over budget: objective %s has spent %d of %d", obj, sp.Spent, ob.Budget))
					continue
				}
				sp.Spent++
				st.Spend[obj] = sp
			}
		}
		v := Version{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text}
		switch e.Kind {
		case KindFile:
			if t != nil {
				orphan(e, "task already filed")
				continue
			}
			t = &Task{ID: e.Task, Objective: e.Objective, FiledBy: e.Agent, FiledAt: e.At, Sections: map[string]*Section{},
				Source: e.Source, TTL: e.TTL}
			for name, text := range e.Sections {
				t.Sections[name] = &Section{Current: Version{ID: e.ID, By: e.Agent, At: e.At, Text: text}}
			}
			st.Tasks[e.Task] = t
			giveKey(st, t, e)
		case KindPatch:
			sec := t.Sections[e.Section]
			switch {
			case sec == nil && e.Base == "":
				t.Sections[e.Section] = &Section{Current: v}
			case sec == nil:
				orphan(e, "patch names a base for a section that does not exist")
			case e.Base == sec.Current.ID:
				held := e.Fence != 0 || heldBy(fences[e.Task], e.Agent, e.At)
				if e.Section == "done-when" && Claims(sec.Current.Text) != Claims(v.Text) {
					// An agent that has held the task rewriting what it is
					// judged by is flagged for the verifier, leased or not,
					// against the claims before its first rewrite. One that
					// never held it clears the flag only by putting back
					// every agreed line, so an unrelated edit cannot pass a
					// narrowing on unjudged.
					switch {
					case !held:
						if keepsAll(Claims(v.Text), t.AgreedClaims) {
							t.ClaimsRewritten, t.AgreedClaims = nil, ""
						}
					case t.ClaimsRewritten == nil:
						t.AgreedClaims = Claims(sec.Current.Text)
						fallthrough
					default:
						t.ClaimsRewritten = &Entry{ID: e.ID, By: e.Agent, At: e.At}
					}
				}
				if e.Section == "spec" {
					switch {
					case !held:
						t.AgreedSpec = nil
					case t.AgreedSpec == nil:
						was := sec.Current
						t.AgreedSpec = &was
					}
				}
				v.Supersedes = sec.Current.ID
				sec.History = append(sec.History, sec.Current)
				sec.Current = v
				dropAgreed(t, e.Section)
			case v.Text == sec.Current.Text:
				// Built on an old version but saying what the current one
				// says: nothing for a judge to choose between.
			case reviseOwn(t, e, v):
				// The author revised its own open proposal: still one contest.
			default:
				// Built on a version that is no longer current: keep both sides.
				t.Contested = append(t.Contested, Contest{Section: e.Section, Current: sec.Current.ID, Proposed: v, Base: e.Base})
			}
		case KindEvidence:
			t.Evidence = append(t.Evidence, Entry{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text, Ref: e.Ref, Spent: e.Spent})
		case KindHandoff:
			t.Handoffs = append(t.Handoffs, Entry{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text, Reason: e.Reason})
		case KindResolve:
			if !resolve(t, e.Section, e.Winner) {
				orphan(e, "resolve names no open contest on that section")
			}
		case KindRetarget:
			t.Objective = e.Objective
		case KindAsk, KindAnswer:
			if why := applyQuestion(t, e); why != "" {
				orphan(e, why)
				continue
			}
		case KindRedact:
			if taskOf[e.Redacts] != e.Task {
				orphan(e, "redacts names no event on "+e.Task)
				continue
			}
			t.Redactions = append(t.Redactions, Redaction{Event: e.Redacts, By: e.Agent, At: e.At})
		case KindComment:
			if why := applyComment(t, e); why != "" {
				orphan(e, why)
				continue
			}
		case KindStatus:
			// The workflow is checked when a move is written (Gate.SetStatus),
			// never again on read: changing the workflow later must not
			// rewrite moves that were allowed when they were made.
			t.StatusWas, t.Status, t.StatusAt, t.StatusBy = t.Status, e.Status, e.At, e.Agent
			d, ok := FindStatus(StatusesOf(o.Auth), e.Status)
			if ok {
				t.Status = d.Name
			}
			t.Untriaged = ok && d.Stage == StageTriage
		case KindFields:
			if err := CheckFields(t, e.Event, e.Agent); err != nil {
				orphan(e, err.Error())
				continue
			}
			applyFields(t, e.Event)
			if _, ok := e.Set["assignee"]; ok {
				t.Assigned = &Entry{ID: e.ID, By: e.Agent, At: e.At}
			}
			giveKey(st, t, e)
		case KindHold, KindUnhold:
			t.Holds = append(t.Holds, Entry{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text})
		case KindReopen:
			t.Reopens = append(t.Reopens, Reopen{Entry: Entry{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text}, Verifier: e.Of})
		case KindClose:
			if t.Closed != nil {
				orphan(e, "task already closed")
				continue
			}
			t.Closed = &Entry{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text}
			t.ClosedAs = e.Outcome
		case KindUnclose:
			if why := unclose(t, e, StatusesOf(o.Auth)); why != "" {
				orphan(e, why)
				continue
			}
		}
		if e.At > t.LastAt {
			t.LastAt, t.LastBy = e.At, e.Agent
		}
		if st.Activity != nil {
			st.Activity = append(st.Activity, Act{Agent: e.Agent, Kind: e.Kind, Task: e.Task, At: e.At})
		}
	}
	st.Orphans = append(st.Orphans, o.Markers...)
	// Fenced work is shown with its task, so a dropped tick or evidence is
	// seen as dropped and not just missing.
	for _, e := range fencedOut {
		if t := st.Tasks[e.Task]; t != nil {
			t.Fenced = append(t.Fenced, Entry{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text})
		}
	}
	sort.SliceStable(st.Orphans, func(i, j int) bool { return st.Orphans[i].Task < st.Orphans[j].Task })
}

// MayWrite reports whether agent may write an event of kind at a time,
// under RolesFor and the current policy: the one check the fold, Close and
// the batch path share.
func MayWrite(a Auth, agent, kind string, at int64) bool {
	return canAny(a, agent, RolesFor[kind], at)
}

func canAny(a Auth, agent string, roles []string, at int64) bool {
	for _, r := range roles {
		if a.Can(agent, r, at) {
			return true
		}
	}
	return false
}

// resolve settles every open contest on a section in favour of winner, which
// is either the section's current version or one contest's proposal.
func resolve(t *Task, section, winner string) bool {
	sec := t.Sections[section]
	if sec == nil {
		return false
	}
	var open, rest []Contest
	for _, c := range t.Contested {
		if c.Section == section {
			open = append(open, c)
		} else {
			rest = append(rest, c)
		}
	}
	if len(open) == 0 {
		return false
	}
	found := winner == sec.Current.ID
	for _, c := range open {
		if c.Proposed.ID == winner {
			found = true
		}
	}
	if !found {
		return false
	}
	for _, c := range open {
		if c.Proposed.ID == winner {
			p := c.Proposed
			p.Supersedes = sec.Current.ID
			sec.History = append(sec.History, sec.Current)
			sec.Current = p
		} else {
			t.Rejected = append(t.Rejected, c.Proposed)
		}
	}
	t.Contested = rest
	return true
}

// reviseOwn replaces the open proposal on e's section that e is built on,
// when e's author made it, and says whether it did. Each revision of a
// proposal nobody has judged yet is the author's newer word on it, so a
// writer that keeps proposing over a section another owns leaves one
// contest, not one per write. A patch on someone else's proposal is a
// disagreement with it and still contests.
func reviseOwn(t *Task, e Recorded, v Version) bool {
	for i, c := range t.Contested {
		if c.Section == e.Section && c.Proposed.ID == e.Base && c.Proposed.By == e.Agent {
			v.Supersedes = c.Proposed.ID
			t.Contested[i].Proposed = v
			return true
		}
	}
	return false
}

// dropAgreed drops each open contest on section whose proposal says what
// the section now says: a later write agreed with it, and a judge would
// choose between two copies of one text.
func dropAgreed(t *Task, section string) {
	cur := t.Sections[section].Current.Text
	var rest []Contest
	for _, c := range t.Contested {
		if c.Section != section || c.Proposed.Text != cur {
			rest = append(rest, c)
		}
	}
	t.Contested = rest
}

// JSON renders state byte-stably.
func (s *State) JSON() []byte {
	b, _ := json.Marshal(s)
	return b
}

// Hash is a "nothing changed" signal: equal hashes, equal state.
func (s *State) Hash() string {
	h := sha256.Sum256(s.JSON())
	return hex.EncodeToString(h[:])
}

// ContestsBy lists contests whose proposal an agent wrote, so its next read
// can tell it that its patch did not land.
func (s *State) ContestsBy(agent string) []Contest {
	var out []Contest
	ids := make([]string, 0, len(s.Tasks))
	for id := range s.Tasks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for _, c := range s.Tasks[id].Contested {
			if c.Proposed.By == agent {
				c.Task = id
				out = append(out, c)
			}
		}
	}
	return out
}

func fenced(e Recorded, fences map[string]map[int]Tenure, place func(string) ([]string, int, bool)) string {
	t, ok := fences[e.Task][e.Fence]
	switch {
	case !ok:
		return fmt.Sprintf("fenced: no lease epoch %d on record", e.Fence)
	case t.Holder != e.Agent:
		return fmt.Sprintf("fenced: epoch %d was held by %q", e.Fence, t.Holder)
	case t.End != 0 && e.At > t.End:
		return fmt.Sprintf("fenced: epoch %d ended before this was written", e.Fence)
	case t.End != 0 && t.Upto != nil && !upTo(e, t.Upto, place):
		return fmt.Sprintf("fenced: written after epoch %d ended, though dated before", e.Fence)
	}
	return ""
}

// once drops every repeat of an event read more than once: from two lane
// refs that name one chain, or one ref inside another's. An event's id is
// its commit, and a commit has one encoding that verifies (checkCommit), so
// each signed event counts once however many refs reach it.
func once(in []Recorded) []Recorded {
	seen := make(map[string]bool, len(in))
	var out []Recorded // a copy only when there is a repeat to drop
	for i, e := range in {
		switch {
		case !seen[e.ID]:
			seen[e.ID] = true
			if out != nil {
				out = append(out, e)
			}
		case out == nil:
			out = append(make([]Recorded, 0, len(in)), in[:i]...)
		}
	}
	if out == nil {
		return in
	}
	return out
}

// upTo reports whether e sits at or before one of tips in its own lane: a
// lease end's or a retirement's cutoff. A tip on no lane the reader walked
// (the zero oid, for an agent that had none) lets nothing after it count.
// Without a place to judge by, or for an event read from no lane, it
// judges nothing.
//
// A commit read in two lane refs (two names for one chain) sits at the same
// seq in each, so e is at or before a tip when they share any lane: one
// first-parent chain holds both, and seq orders it.
func upTo(e Recorded, tips []string, place func(string) ([]string, int, bool)) bool {
	if place == nil || e.Seq == 0 {
		return true
	}
	mine, _, ok := place(e.ID)
	if !ok {
		mine = []string{e.Lane}
	}
	for _, t := range tips {
		if lanes, seq, ok := place(t); ok && e.Seq <= seq && slices.ContainsFunc(lanes, func(l string) bool { return slices.Contains(mine, l) }) {
			return true
		}
	}
	return false
}

// heldBy reports whether agent held a lease on the task starting at or
// before at.
func heldBy(tenures map[int]Tenure, agent string, at int64) bool {
	for _, t := range tenures {
		if t.Holder == agent && t.Start <= at {
			return true
		}
	}
	return false
}

// giveKey gives t the short name e carries: on its filing, or later on a
// fields event, as when a task filed in tafereel gets a Linear issue. The
// key ref lets one task have a name, and a task keeps its first; a second
// naming (a hand-written event) is recorded as an orphan and changes
// nothing.
func giveKey(st *State, t *Task, e Recorded) {
	if e.Key == "" || t.Key == e.Key {
		return
	}
	if other, taken := st.Keys[e.Key]; taken {
		st.Orphans = append(st.Orphans, Orphan{ID: e.ID, Task: e.Task, Reason: "key " + e.Key + " already names " + other})
		return
	}
	if t.Key != "" {
		st.Orphans = append(st.Orphans, Orphan{ID: e.ID, Task: e.Task, Reason: "key " + e.Key + ": task is already " + t.Key})
		return
	}
	t.Key = e.Key
	st.Keys[e.Key] = e.Task
}
